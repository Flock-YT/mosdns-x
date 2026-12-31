package console

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sync/singleflight"
)

var (
	locationBucket = []byte("ip-locations-v2")
	expiryBucket   = []byte("ip-location-expiry-v2")
)

const builtinLifetime = 30 * 24 * time.Hour

// Each saved configuration owns its own singleflight and backoff. A slow
// response can never repopulate a cache cleared by a subsequent configuration.
type locationSource struct {
	settings locationSettings
	sealed   []byte
	blocked  bool
	revision uint64
	ctx      context.Context
	cancel   context.CancelFunc
	pending  singleflight.Group
	retryAt  atomic.Int64
}

// install publishes the source only after its settings and cache replacement
// have committed. Stop old scripts, queued work and HTTP requests together.
// Called during startup or under the mutation lock.
func (l *locationCache) install(s *locationSource) {
	prev := l.source.Load()
	if prev != nil {
		s.revision = prev.revision + 1
	}
	s.ctx, s.cancel = context.WithCancel(l.ctx)
	l.source.Store(s)
	if prev != nil {
		prev.cancel()
	}
}

func (s *locationSource) ttl() time.Duration {
	if !s.settings.Custom {
		return builtinLifetime
	}
	return time.Duration(s.settings.CacheDays) * 24 * time.Hour
}

type locationCache struct {
	db       *bolt.DB
	now      func() time.Time
	client   http.Client
	slots    chan struct{}
	source   atomic.Pointer[locationSource]
	mutation sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	wake     chan struct{}
	done     chan struct{}
}

func (l *locationCache) init(db *bolt.DB, panel bool) error {
	l.db, l.now = db, time.Now
	// v1 stored no original lookup time. Never derive an approximate age
	// from its month-end-clamped expiry or reuse its four-month TTL.
	if err := db.Update(func(tx *bolt.Tx) error {
		legacy := []byte("ip-locations-v1")
		if tx.Bucket(legacy) != nil {
			return tx.DeleteBucket(legacy)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := l.sweep(l.now()); err != nil {
		return err
	}
	l.ctx, l.cancel = context.WithCancel(context.Background())
	if panel {
		if err := l.loadSource(); err != nil {
			l.cancel()
			return err
		}
		l.slots = make(chan struct{}, locationConcurrency)
		l.client = http.Client{
			Timeout: 3 * time.Second,
			Transport: &http.Transport{
				DialContext:            dialLocation,
				MaxResponseHeaderBytes: 16 << 10,
				DisableKeepAlives:      true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	l.wake, l.done = make(chan struct{}, 1), make(chan struct{})
	go l.cleanup()
	return nil
}

func (l *locationCache) close() {
	if l.cancel != nil {
		l.cancel()
		<-l.done
	}
}

type locationRecord struct {
	Label   string
	Expires int64
}

func (l *locationCache) cached(key string) string {
	var record locationRecord
	err := l.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(locationBucket); b != nil {
			if data := b.Get([]byte(key)); data != nil {
				return json.Unmarshal(data, &record)
			}
		}
		return nil
	})
	if err != nil || record.Expires <= l.now().UnixMilli() {
		return ""
	}
	return record.Label
}

func locationExpiryKey(expires int64, key string) []byte {
	return append(binary.BigEndian.AppendUint64(nil, uint64(expires)), key...)
}

func (l *locationCache) put(s *locationSource, key, label string, started time.Time) {
	expires := started.Add(s.ttl()).UnixMilli()
	if s.ttl() <= 0 || expires <= l.now().UnixMilli() {
		return
	}
	l.mutation.Lock()
	defer l.mutation.Unlock()
	if s != l.source.Load() {
		return
	}
	data, _ := json.Marshal(locationRecord{label, expires})
	// A failed cache write must not hide a successful lookup.
	if err := l.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(locationBucket)
		if err != nil {
			return err
		}
		idx, err := tx.CreateBucketIfNotExists(expiryBucket)
		if err != nil {
			return err
		}
		if old := b.Get([]byte(key)); old != nil {
			var rec locationRecord
			if json.Unmarshal(old, &rec) == nil {
				if err := idx.Delete(locationExpiryKey(rec.Expires, key)); err != nil {
					return err
				}
			}
		}
		if err := b.Put([]byte(key), data); err != nil {
			return err
		}
		return idx.Put(locationExpiryKey(expires, key), nil)
	}); err == nil {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

// The expiry index is maintained in the same transactions as the labels.
// DNS-only mode only needs the index and never loads a provider or its key.
func (l *locationCache) sweep(now time.Time) error {
	return l.db.Update(func(tx *bolt.Tx) error {
		b, idx := tx.Bucket(locationBucket), tx.Bucket(expiryBucket)
		if idx == nil {
			return nil
		}
		cursor := idx.Cursor()
		for k, _ := cursor.First(); k != nil; k, _ = cursor.First() {
			if len(k) > 8 {
				if int64(binary.BigEndian.Uint64(k)) > now.UnixMilli() {
					break
				}
				if b != nil {
					if err := b.Delete(k[8:]); err != nil {
						return err
					}
				}
			}
			if err := cursor.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}

func (l *locationCache) cleanup() {
	defer close(l.done)
	for {
		var first int64
		err := l.db.View(func(tx *bolt.Tx) error {
			if idx := tx.Bucket(expiryBucket); idx != nil {
				if k, _ := idx.Cursor().First(); len(k) >= 8 {
					first = int64(binary.BigEndian.Uint64(k))
				}
			}
			return nil
		})
		delay := time.Hour // recheck wall clock jumps
		if err != nil {
			delay = time.Minute
		} else if first != 0 {
			delay = min(delay, time.Until(time.UnixMilli(first)))
			if delay <= 0 {
				if l.sweep(time.Now()) == nil {
					continue
				}
				delay = time.Minute
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-l.ctx.Done():
			timer.Stop()
			return
		case <-l.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
