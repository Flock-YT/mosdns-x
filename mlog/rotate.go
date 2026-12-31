package mlog

import (
	"bufio"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Rotation is opt-in. Unlike the single-file retention writer, this writer
// never keeps a per-record index or rewrites unexpired lines on the DNS path.
type rotator struct {
	mu              sync.Mutex
	path, dir       string
	file            *os.File
	retention, span time.Duration
	size, limit     int64
	first, last     time.Time
	legacy          bool
	now             func() time.Time
	done            chan struct{}
	worker          sync.WaitGroup
	close           sync.Once
	closeErr        error
}

func newRotator(path string, retention time.Duration) (*rotator, error) {
	path, err := retentionPath(path, retention)
	if err != nil {
		return nil, err
	}
	r := &rotator{path: path, dir: path + ".mosdns-archive", retention: retention, span: min(24*time.Hour, max(time.Second, retention/24)), limit: 16 << 20, now: time.Now, done: make(chan struct{})}
	if err = os.Mkdir(r.dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	fi, err := os.Lstat(r.dir)
	if err != nil || !fi.IsDir() {
		return nil, errors.New("invalid log archive directory")
	}
	if err = r.ensureCurrent(); err != nil {
		return nil, err
	}
	if err = r.maintain(); err != nil {
		if r.file != nil {
			r.file.Close()
		}
		return nil, err
	}
	r.worker.Add(1)
	go func() {
		defer r.worker.Done()
		tick := time.NewTicker(min(r.span, time.Minute))
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				if err := r.maintain(); err != nil {
					fmt.Fprintln(os.Stderr, "log archive maintenance:", err)
				}
			case <-r.done:
				return
			}
		}
	}()
	return r, nil
}

func (r *rotator) ensureCurrent() error {
	fi, err := os.Lstat(r.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if fi != nil && !fi.Mode().IsRegular() {
		return errors.New("log.rotate requires a regular file")
	}
	if r.file != nil {
		prev, err := r.file.Stat()
		if err != nil {
			return err
		}
		if os.SameFile(prev, fi) && prev.Size() == r.size {
			return nil
		}
		r.file.Close()
		r.file = nil
	}
	f, err := os.OpenFile(r.path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	fi, err = f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return errors.New("invalid active log file")
	}
	r.size = fi.Size()
	r.first, r.last, r.legacy = time.Time{}, time.Time{}, false
	// Inspect inherited content once. Unknown lines must not be auto-deleted.
	if r.size > 0 {
		// Keep startup memory bounded even for an unrelated file with a
		// single huge line. Archive it intact for manual review.
		reader := bufio.NewReaderSize(io.NewSectionReader(f, 0, r.size), 256<<10)
		for {
			line, e := reader.ReadSlice('\n')
			if e == bufio.ErrBufferFull || e == io.EOF && len(line) > 0 {
				r.legacy = true
				break
			}
			if e != nil && e != io.EOF {
				f.Close()
				return e
			}
			if len(line) > 0 {
				ts, ok := logRecordTime(line)
				if !ok {
					r.legacy = true
					break
				}
				r.first = earlierExpiry(r.first, ts)
				if r.last.Before(ts) {
					r.last = ts
				}
			}
			if e == io.EOF {
				break
			}
		}
	}
	r.file = f
	return nil
}

var archiveName = regexp.MustCompile(`^part-([0-9]{1,19})-[a-f0-9]{24}\.log$`)

func (r *rotator) rotate(now time.Time, extra int64) error {
	if err := r.ensureCurrent(); err != nil {
		return err
	}
	if r.size == 0 || !r.legacy && r.size+extra <= r.limit && now.Before(r.first.Add(r.span)) {
		return nil
	}
	fi, err := os.Lstat(r.dir)
	if err != nil || !fi.IsDir() {
		return errors.New("invalid log archive directory")
	}
	var id [12]byte
	rand.Read(id[:])
	name := fmt.Sprintf("part-%d-%x.log", r.last.UnixNano(), id)
	if r.legacy {
		name = fmt.Sprintf("legacy-%x.log", id)
	}
	if err = r.file.Sync(); err != nil {
		return err
	}
	info, err := r.file.Stat()
	if err != nil {
		return err
	}
	if err = r.file.Close(); err != nil {
		r.file = nil
		return err
	}
	r.file = nil
	if err = os.Rename(r.path, filepath.Join(r.dir, name)); err != nil {
		return err
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_EXCL|os.O_RDWR|os.O_APPEND, info.Mode().Perm())
	if err != nil {
		return err
	}
	r.file = f
	r.size = 0
	r.first, r.last, r.legacy = time.Time{}, time.Time{}, false
	return nil
}

func (r *rotator) maintain() error {
	r.mu.Lock()
	now := r.now()
	err := r.rotate(now, 0)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	fi, err := os.Lstat(r.dir)
	if err != nil || !fi.IsDir() {
		return errors.New("invalid log archive directory")
	}
	items, err := os.ReadDir(r.dir)
	if err != nil {
		return err
	}
	for _, item := range items {
		match := archiveName.FindStringSubmatch(item.Name())
		if match == nil || !item.Type().IsRegular() {
			continue
		}
		ns, e := strconv.ParseInt(match[1], 10, 64)
		if e != nil || time.Unix(0, ns).After(now.Add(-r.retention)) {
			continue
		}
		if e = os.Remove(filepath.Join(r.dir, item.Name())); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	return nil
}

func (r *rotator) Write(data []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return 0, os.ErrClosed
	default:
	}
	now := r.now()
	if err := r.rotate(now, int64(len(data))); err != nil {
		fmt.Fprintln(os.Stderr, "log rotation failed:", err)
		if err = r.ensureCurrent(); err != nil {
			return 0, err
		}
	}
	n, err := r.file.Write(data)
	if n > 0 {
		r.size += int64(n)
		if r.first.IsZero() {
			r.first = now
		}
		if r.last.Before(now) {
			r.last = now
		}
	}
	return n, err
}
func (r *rotator) Sync() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return os.ErrClosed
	}
	return r.file.Sync()
}
func (r *rotator) Close() error {
	r.close.Do(func() {
		close(r.done)
		r.worker.Wait()
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.file != nil {
			r.closeErr = errors.Join(r.file.Sync(), r.file.Close())
			r.file = nil
		}
	})
	return r.closeErr
}
