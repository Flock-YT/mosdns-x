package runtimehistory

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	berrors "go.etcd.io/bbolt/errors"
)

const (
	segmentLimit = 512 << 10
	stampSize    = 16
)

var (
	rows        = []byte("runtime-messages-v1")
	byLevel     = []byte("levels")
	byComponent = []byte("components")
	ErrFilter   = errors.New("请检查运行日志的时间、级别、组件和翻页参数")
)

type Entry struct {
	Time      int64  `json:"time"` // Unix milliseconds
	Level     string `json:"level"`
	Component string `json:"component"`
	Message   string `json:"message"`
}
type Filter struct {
	From, To                          int64 // Unix milliseconds, [from,to)
	Level, Component, Keyword, Cursor string
	Limit                             int
}

func (f Filter) valid() bool {
	switch f.Level {
	case "", "INFO", "WARN", "ERROR":
	default:
		return false
	}
	if f.Cursor != "" {
		k, e := base64.RawURLEncoding.Strict().DecodeString(f.Cursor)
		if e != nil || len(k) != stampSize {
			return false
		}
	}
	return f.From >= 0 && (f.To == 0 || f.To > f.From) && len(f.Component) <= 96 && len(f.Keyword) <= 256 &&
		!strings.ContainsRune(f.Component, 0) && f.Limit >= 0 && f.Limit <= 200
}

type Page struct {
	Items      []Entry `json:"items"`
	NextCursor string  `json:"nextCursor"`
	Status     Status  `json:"status"`
}

// One writer owns all segment handles and this metadata. Keep only the newest
// segment open between operations so 32-bit routers can search long histories.
type archive struct {
	dir    string
	parts  []*segment
	bytes  int64
	active *bolt.DB
	seq    uint64
}
type segment struct {
	path        string
	info        os.FileInfo
	first, last int64
}

func connect(path string, expected os.FileInfo, read bool) (*bolt.DB, error) {
	opts := bolt.Options{ReadOnly: read, Timeout: 200 * time.Millisecond, MaxSize: segmentLimit, PageSize: 4096}
	opts.OpenFile = func(path string, flags int, mode os.FileMode) (*os.File, error) {
		if expected == nil {
			return os.OpenFile(path, flags|os.O_EXCL, mode)
		}
		// A closed segment might have been replaced between maintenance
		// cycles. Never reopen someone else's file for expiration or search.
		if fi, err := os.Lstat(path); err != nil || !os.SameFile(fi, expected) {
			return nil, ErrUnavailable
		}
		f, err := os.OpenFile(path, flags&^os.O_CREATE, mode)
		if err != nil {
			return nil, err
		}
		if fi, err := f.Stat(); err != nil || !os.SameFile(fi, expected) {
			_ = f.Close()
			return nil, ErrUnavailable
		}
		return f, nil
	}
	return bolt.Open(path, 0600, &opts)
}
func (a *archive) load(dir string) error {
	a.dir = dir
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		var id uint64
		if _, err := fmt.Sscanf(e.Name(), "history-%020d.db", &id); err != nil || e.Name() != fmt.Sprintf("history-%020d.db", id) {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > segmentLimit {
			return ErrUnavailable
		}
		part := &segment{path: filepath.Join(dir, e.Name()), info: fi}
		err = a.visit(part, func(tx *bolt.Tx) error {
			b := tx.Bucket(rows)
			if b == nil || tx.Bucket(byLevel) == nil || tx.Bucket(byComponent) == nil {
				return ErrUnavailable
			}
			first, _ := b.Cursor().First()
			last, _ := b.Cursor().Last()
			if len(first) != stampSize || len(last) != stampSize {
				return ErrUnavailable
			}
			part.first = int64(binary.BigEndian.Uint64(first))
			part.last = int64(binary.BigEndian.Uint64(last))
			a.seq = binary.BigEndian.Uint64(last[8:])
			return nil
		})
		if err != nil {
			return err
		}
		a.parts = append(a.parts, part)
		a.bytes += fi.Size()
	}
	return nil
}
func (a *archive) visit(part *segment, fn func(*bolt.Tx) error) error {
	if a.active != nil && a.active.Path() == part.path {
		return a.active.View(fn)
	}
	db, err := connect(part.path, part.info, true)
	if err != nil {
		return err
	}
	defer db.Close()
	return db.View(fn)
}
func (a *archive) close() error {
	if a.active == nil {
		return nil
	}
	err := a.active.Close()
	a.active = nil
	return err
}
func (a *archive) oldest() int64 {
	if len(a.parts) > 0 {
		return a.parts[0].first
	}
	return 0
}
func (a *archive) drop() error {
	p := a.parts[0]
	if a.active != nil && p.path == a.active.Path() {
		if err := a.close(); err != nil {
			return err
		}
	}
	fi, err := os.Lstat(p.path)
	if err != nil || !os.SameFile(fi, p.info) {
		return ErrUnavailable
	}
	if err = os.Remove(p.path); err != nil {
		return err
	}
	a.bytes -= p.info.Size()
	a.parts = a.parts[1:]
	return nil
}
func (a *archive) trim(limit int64) error {
	// A resized policy may leave a partially filled file at the tail. Its
	// next write must still fit, with all older segments counted.
	if a.active != nil && limit > 0 {
		limit -= segmentLimit - a.parts[len(a.parts)-1].info.Size()
	}
	for len(a.parts) > 0 && a.bytes > limit {
		if err := a.drop(); err != nil {
			return err
		}
	}
	return nil
}
func (a *archive) updateSize(p *segment) error {
	fi, err := os.Lstat(p.path)
	if err != nil || !os.SameFile(fi, p.info) {
		return ErrUnavailable
	}
	a.bytes += fi.Size() - p.info.Size()
	p.info = fi
	return nil
}
func (a *archive) newSegment(limit int64) error {
	if err := a.close(); err != nil {
		return err
	}
	// Reserve the entire possible file including indexes before growing it.
	if err := a.trim(limit - segmentLimit); err != nil {
		return err
	}
	path := filepath.Join(a.dir, fmt.Sprintf("history-%020d.db", a.seq+1))
	db, err := connect(path, nil, false)
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		db.Close()
		return err
	}
	a.active = db
	a.parts = append(a.parts, &segment{path: path, info: fi})
	a.bytes += fi.Size()
	return nil
}
func key(ts int64, seq uint64) []byte {
	k := make([]byte, stampSize)
	binary.BigEndian.PutUint64(k, uint64(ts))
	binary.BigEndian.PutUint64(k[8:], seq)
	return k
}
func index(value string, k []byte) []byte { return append([]byte(value+"\x00"), k...) }

func (a *archive) append(batch []Entry, limit int64) error {
	if a.active == nil {
		if err := a.newSegment(limit); err != nil {
			return err
		}
	}
	p := a.parts[len(a.parts)-1]
	last := p.last
	if len(a.parts) > 1 && last == 0 {
		last = a.parts[len(a.parts)-2].last
	}
	for i := range batch {
		// Keep keys ordered even when goroutines reach the queue out of order.
		last = max(last, batch[i].Time)
		batch[i].Time = last
	}
	var rotate bool
	err := a.active.Update(func(tx *bolt.Tx) error {
		for _, bucket := range [][]byte{rows, byLevel, byComponent} {
			if _, err := tx.CreateBucketIfNotExists(bucket); err != nil {
				return err
			}
		}
		events, levels, components := tx.Bucket(rows), tx.Bucket(byLevel), tx.Bucket(byComponent)
		events.FillPercent = .9
		for i, e := range batch {
			k := key(e.Time, a.seq+uint64(i)+1)
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			if err = events.Put(k, raw); err != nil {
				return err
			}
			if err = levels.Put(index(e.Level, k), nil); err != nil {
				return err
			}
			if err = components.Put(index(e.Component, k), nil); err != nil {
				return err
			}
		}
		// Leave room for copy-on-write pages when trimming partial segments.
		rotate = tx.Size() >= segmentLimit/2
		return nil
	})
	if sizeErr := a.updateSize(p); sizeErr != nil {
		return sizeErr
	}
	if err != nil {
		if p.first == 0 {
			_ = a.close()
			if os.Remove(p.path) == nil {
				a.bytes -= p.info.Size()
				a.parts = a.parts[:len(a.parts)-1]
			}
		} else if errors.Is(err, berrors.ErrMaxSizeReached) {
			if err = a.close(); err == nil {
				return a.append(batch, limit)
			}
		}
		return err
	}
	a.seq += uint64(len(batch))
	if p.first == 0 {
		p.first = batch[0].Time
	}
	p.last = last
	if rotate {
		return a.close()
	}
	return nil
}

// Expire closed segments as files. Only the segment straddling the current
// cutoff needs individual deletions, including its two secondary indexes.
func (a *archive) purge(cutoff, limit int64) error {
	if err := a.trim(limit); err != nil {
		return err
	}
	for len(a.parts) > 0 && a.parts[0].last <= cutoff {
		if err := a.drop(); err != nil {
			return err
		}
	}
	if len(a.parts) == 0 || a.parts[0].first > cutoff {
		return nil
	}
	p := a.parts[0]
	db := a.active
	if db == nil || db.Path() != p.path {
		var err error
		db, err = connect(p.path, p.info, false)
		if err != nil {
			return err
		}
		// Only grow a closed segment within the unused part of our budget.
		spare := limit - a.bytes
		if a.active != nil {
			spare -= segmentLimit - a.parts[len(a.parts)-1].info.Size()
		}
		db.MaxSize = int(min(int64(segmentLimit), p.info.Size()+max(int64(0), spare)))
	}
	var first int64
	err := db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(rows)
		if b == nil || tx.Bucket(byLevel) == nil || tx.Bucket(byComponent) == nil {
			return ErrUnavailable
		}
		cur := b.Cursor()
		for {
			k, v := cur.First()
			if len(k) != stampSize {
				return ErrUnavailable
			}
			first = int64(binary.BigEndian.Uint64(k))
			if first > cutoff {
				return nil
			}
			var e Entry
			if err := json.Unmarshal(v, &e); err != nil {
				return err
			}
			if err := tx.Bucket(byLevel).Delete(index(e.Level, k)); err != nil {
				return err
			}
			if err := tx.Bucket(byComponent).Delete(index(e.Component, k)); err != nil {
				return err
			}
			if err := cur.Delete(); err != nil {
				return err
			}
		}
	})
	if db != a.active {
		err = errors.Join(err, db.Close())
	}
	if errors.Is(err, berrors.ErrMaxSizeReached) {
		return a.drop()
	}
	if err == nil {
		p.first = first
	}
	if sizeErr := a.updateSize(p); sizeErr != nil {
		return sizeErr
	}
	return errors.Join(err, a.trim(limit))
}

func (a *archive) search(ctx context.Context, f Filter, cutoff int64, out *Page) error {
	if f.Limit == 0 {
		f.Limit = 50
	}
	f.From = max(f.From, cutoff+1)
	if f.To == 0 {
		f.To = 1<<63 - 1
	}
	end := key(f.To, 0)
	if f.Cursor != "" {
		cursor, _ := base64.RawURLEncoding.DecodeString(f.Cursor)
		if bytes.Compare(cursor, end) < 0 {
			end = cursor
		}
	}
	needle := strings.ToLower(f.Keyword)
	bucket := rows
	var prefix []byte
	if f.Component != "" {
		bucket = byComponent
		prefix = index(f.Component, nil)
	} else if f.Level != "" {
		bucket = byLevel
		prefix = index(f.Level, nil)
	}
	var prev string
	for i := len(a.parts) - 1; i >= 0; i-- {
		p := a.parts[i]
		if p.first >= f.To || p.last < f.From {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err := a.visit(p, func(tx *bolt.Tx) error {
			b := tx.Bucket(bucket)
			if b == nil || tx.Bucket(rows) == nil {
				return ErrUnavailable
			}
			c := b.Cursor()
			c.Seek(append(prefix, end...))
			for k, v := c.Prev(); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Prev() {
				if err := ctx.Err(); err != nil {
					return err
				}
				primary := k[len(prefix):]
				if len(primary) != stampSize {
					return ErrUnavailable
				}
				if int64(binary.BigEndian.Uint64(primary)) < f.From {
					break
				}
				if len(prefix) > 0 {
					v = tx.Bucket(rows).Get(primary)
				}
				var e Entry
				if err := json.Unmarshal(v, &e); err != nil {
					return err
				}
				if f.Level != "" && f.Level != e.Level || !strings.Contains(strings.ToLower(e.Message), needle) {
					continue
				}
				if len(out.Items) == f.Limit {
					out.NextCursor = prev
					return nil
				}
				out.Items = append(out.Items, e)
				prev = base64.RawURLEncoding.EncodeToString(primary)
			}
			return nil
		})
		if err != nil || out.NextCursor != "" {
			return err
		}
	}
	return nil
}
