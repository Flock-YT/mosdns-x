package dnsstats

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Rotate on time and size. Old segments are normally dropped whole, and no
// request needs to map the entire retention window, even on 32-bit systems.
const segmentLimit = 128 << 20

var bucketName = []byte("v1")
var errCorrupt = errors.New("invalid statistics data")

type segment struct {
	path   string
	number uint32
	size   int64
}

type archive struct {
	dir     string
	span    time.Duration
	maxSize int64
	bytes   atomic.Int64
	mu      sync.RWMutex
	parts   map[int64][]*segment
	active  *bolt.DB // only opened or replaced by the single queued writer
}

func (a *archive) period(t time.Time) int64 {
	return t.Truncate(a.span).Unix()
}

func filename(period int64, number uint32) string {
	return fmt.Sprintf("%012d-%08d.db", period, number)
}

func loadArchive(dir string, span time.Duration) (*archive, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	a := &archive{dir: dir, span: span, maxSize: segmentLimit, parts: make(map[int64][]*segment)}
	for _, entry := range entries {
		var p int64
		var n uint32
		if _, err := fmt.Sscanf(entry.Name(), "%d-%d.db", &p, &n); err != nil || filename(p, n) != entry.Name() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("invalid statistics segment type")
		}
		part := &segment{filepath.Join(dir, entry.Name()), n, info.Size()}
		a.parts[p] = append(a.parts[p], part)
		a.bytes.Add(part.size)
	}
	return a, nil
}

func (a *archive) close() error {
	if a.active == nil {
		return nil
	}
	err := a.active.Close()
	a.active = nil
	return err
}

func (a *archive) updateSize(part *segment) {
	if info, err := os.Stat(part.path); err == nil {
		a.bytes.Add(info.Size() - part.size)
		part.size = info.Size()
	}
}

func openDB(path string, readonly bool) (*bolt.DB, error) {
	return bolt.Open(path, 0600, &bolt.Options{ReadOnly: readonly, Timeout: time.Second})
}

// The single writer may reuse the active segment during a long read. Only
// changing segments needs exclusive access, as old transactions must finish
// before their DB can be closed.
func (a *archive) swap(p int64) (*segment, error) {
	parts := a.parts[p]
	var part *segment
	if len(parts) > 0 {
		part = parts[len(parts)-1]
	}
	create := part == nil || part.size >= a.maxSize
	if !create && a.active != nil && a.active.Path() == part.path {
		return part, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if create {
		var n uint32
		if part != nil {
			n = part.number + 1
		}
		part = &segment{number: n, path: filepath.Join(a.dir, filename(p, n))}
	}
	if err := a.close(); err != nil {
		return nil, err
	}
	db, err := openDB(part.path, false)
	if err != nil {
		return nil, err
	}
	a.active = db
	if create {
		a.parts[p] = append(parts, part)
	}
	return part, nil
}

type writeBatch func(*bolt.Bucket, uint32, []record) error

func (a *archive) write(p int64, events []record, fn writeBatch) error {
	part, err := a.swap(p)
	if err != nil {
		return err
	}
	err = a.active.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucketName)
		if err != nil {
			return err
		}
		return fn(b, part.number, events)
	})
	a.updateSize(part)
	return err
}

func (a *archive) periods(from, to time.Time) []int64 {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var result []int64
	first := a.period(from)
	for p := range a.parts {
		if p >= first && time.Unix(p, 0).Before(to) {
			result = append(result, p)
		}
	}
	slices.Sort(result)
	return result
}

func (a *archive) visit(p int64, fn func(*bolt.Bucket) error) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for _, part := range a.parts[p] {
		db := a.active
		if db == nil || db.Path() != part.path {
			var err error
			db, err = openDB(part.path, true)
			if err != nil {
				return err
			}
		}
		err := db.View(func(tx *bolt.Tx) error {
			if b := tx.Bucket(bucketName); b != nil {
				return fn(b)
			}
			return nil
		})
		if db != a.active {
			err = errors.Join(err, db.Close())
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Both indexes start with the UTC timestamp in nanoseconds, in ascending
// order. Queries and expiry can seek without decoding each entry.
func stamp(t time.Time) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(t.UnixNano()))
}

// purge is serialized with writes, while Store.policy excludes readers.
// A zero cutoff indicates an explicit clear of the selected archive.
func (a *archive) purge(cutoff time.Time) error {
	var result error
	for p, parts := range a.parts {
		start := time.Unix(p, 0)
		if !cutoff.IsZero() && !start.Before(cutoff) {
			continue
		}
		whole := cutoff.IsZero() || !start.Add(a.span).After(cutoff)
		kept := parts[:0]
		for _, part := range parts {
			if !whole {
				err := a.expireRows(part, stamp(cutoff))
				result = errors.Join(result, err)
				kept = append(kept, part)
				continue
			}
			if a.active != nil && a.active.Path() == part.path {
				result = errors.Join(result, a.close())
			}
			if err := os.Remove(part.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				result = errors.Join(result, err)
				kept = append(kept, part)
			} else {
				a.bytes.Add(-part.size)
			}
		}
		if len(kept) == 0 {
			delete(a.parts, p)
		} else {
			a.parts[p] = kept
		}
	}
	return result
}

func (a *archive) expireRows(part *segment, before []byte) (err error) {
	db := a.active
	if db == nil || db.Path() != part.path {
		db, err = openDB(part.path, false)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, db.Close()) }()
	}
	defer a.updateSize(part)
	const chunk = 4096
	for {
		n := 0
		err = db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketName)
			if b == nil {
				return nil
			}
			c := b.Cursor()
			// Reposition after each deletion to avoid skipping the next key.
			for n < chunk {
				k, _ := c.First()
				if k == nil || bytes.Compare(k, before) >= 0 {
					break
				}
				// A partially expired hour must use the remaining rows.
				// Discard its whole-hour index in the same transaction.
				if n == 0 {
					for _, name := range [][]byte{clientIPBucket, upstreamTotals, logIndexBucket} {
						if tx.Bucket(name) != nil {
							if err := tx.DeleteBucket(name); err != nil {
								return err
							}
						}
					}
				}
				if err := c.Delete(); err != nil {
					return err
				}
				n++
			}
			return nil
		})
		if err != nil || n < chunk {
			return err
		}
	}
}
