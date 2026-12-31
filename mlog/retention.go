package mlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type retainedLogRecord struct {
	offset, length int64
	expires        time.Time
	endNewline     bool
}
type retentionWriter struct {
	mu            sync.Mutex
	path          string
	retention     time.Duration
	file          *os.File
	records       []retainedLogRecord
	size          int64
	nextExpiry    time.Time
	closed        bool
	closeErr      error
	warnedUnknown bool
	now           func() time.Time
}

func retentionPath(path string, retention time.Duration) (string, error) {
	if retention <= 0 {
		return "", errors.New("log retention must be positive")
	}
	switch path {
	case "", "stdout", "stderr", "/dev/stdout", "/dev/stderr":
		return "", errors.New("log.storge_time requires log.file to be a regular local file path")
	}
	if strings.Contains(path, "://") {
		return "", errors.New("log.storge_time requires log.file to be a regular local file path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return abs, nil
}

func newRetentionWriter(path string, retention time.Duration) (*retentionWriter, error) {
	abs, err := retentionPath(path, retention)
	if err != nil {
		return nil, err
	}
	w := &retentionWriter{path: abs, retention: retention, now: time.Now}
	if err := w.ensureCurrent(); err != nil {
		if w.file != nil {
			w.file.Close()
		}
		return nil, err
	}
	return w, nil
}

func logRecordTime(record []byte) (time.Time, bool) {
	data := bytes.TrimSpace(record)
	if len(data) == 0 {
		return time.Time{}, false
	}
	var value string
	if data[0] == '{' {
		var log struct {
			Time string `json:"time"`
		}
		if json.Unmarshal(data, &log) != nil {
			return time.Time{}, false
		}
		value = log.Time
	} else {
		if i := bytes.IndexAny(data, " \t\r\n"); i >= 0 {
			data = data[:i]
		}
		value = string(data)
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999-0700", time.RFC3339Nano} {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

func (w *retentionWriter) ensureCurrent() error {
	entry, err := os.Lstat(w.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if entry != nil && !entry.Mode().IsRegular() {
		return fmt.Errorf("log.storge_time requires a regular file (not a symlink or device): %s", w.path)
	}
	if w.file != nil {
		current, err := w.file.Stat()
		if err != nil {
			return err
		}
		if entry != nil && os.SameFile(current, entry) {
			if current.Size() == w.size {
				return nil
			}
			return w.reindex(current.Size())
		}
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}
	f, err := os.OpenFile(w.path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0666)
	if err != nil {
		return err
	}
	w.file = f
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("log.file is not a regular file")
	}
	return w.reindex(fi.Size())
}

func (w *retentionWriter) reindex(size int64) error {
	reader := bufio.NewReader(io.NewSectionReader(w.file, 0, size))
	var records []retainedLogRecord
	var offset int64
	var next time.Time
	for offset < size {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		if len(line) == 0 {
			return errors.New("log file changed while indexing")
		}
		rec := retainedLogRecord{offset: offset, length: int64(len(line)), endNewline: line[len(line)-1] == '\n'}
		if ts, ok := logRecordTime(line); ok {
			rec.expires = ts.Add(w.retention)
			next = earlierExpiry(next, rec.expires)
		} else {
			w.warnUnknown()
		}
		records = append(records, rec)
		offset += rec.length
	}
	w.records = records
	w.size = size
	w.nextExpiry = next
	return nil
}

func earlierExpiry(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func (w *retentionWriter) warnUnknown() {
	if !w.warnedUnknown {
		fmt.Fprintln(os.Stderr, "keeping log records with unrecognizable timestamps")
		w.warnedUnknown = true
	}
}

func (w *retentionWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.ensureCurrent(); err != nil {
		return 0, err
	}
	now := w.now()
	var expiry time.Time
	if ts, ok := logRecordTime(p); ok {
		expiry = ts.Add(w.retention)
	} else {
		w.warnUnknown()
	}
	if !w.nextExpiry.IsZero() && !now.Before(w.nextExpiry) {
		if err := w.compact(now); err != nil {
			fmt.Fprintln(os.Stderr, "failed to compact expired logs:", err)
			if err := w.ensureCurrent(); err != nil {
				return 0, err
			}
		}
	}
	if !expiry.IsZero() && !now.Before(expiry) {
		return len(p), nil
	}
	if len(w.records) > 0 && !w.records[len(w.records)-1].endNewline {
		if _, err := w.file.Write([]byte{'\n'}); err != nil {
			return 0, err
		}
		last := &w.records[len(w.records)-1]
		last.endNewline = true
		last.length++
		w.size++
	}
	n, err := w.file.Write(p)
	if n > 0 {
		w.records = append(w.records, retainedLogRecord{w.size, int64(n), expiry, p[n-1] == '\n'})
		w.nextExpiry = earlierExpiry(w.nextExpiry, expiry)
		w.size += int64(n)
	}
	return n, err
}

func (w *retentionWriter) compact(now time.Time) error {
	orig, err := w.file.Stat()
	if err != nil {
		return err
	}
	if w.size != orig.Size() {
		return errors.New("log file size changed before compaction")
	}
	dir := filepath.Dir(w.path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(w.path)+".retention-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(orig.Mode().Perm()); err != nil {
		return err
	}
	for _, rec := range w.records {
		if !rec.expires.IsZero() && !now.Before(rec.expires) {
			continue
		}
		if _, err := io.CopyN(tmp, io.NewSectionReader(w.file, rec.offset, rec.length), rec.length); err != nil {
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	fi, err := os.Lstat(w.path)
	if err != nil {
		return err
	}
	if !os.SameFile(orig, fi) || orig.Size() != fi.Size() || !orig.ModTime().Equal(fi.ModTime()) {
		return errors.New("log file changed during compaction; refusing to replace it")
	}
	if err := replaceLogFile(tmp.Name(), w.path); err != nil {
		return err
	}
	if err := w.ensureCurrent(); err != nil {
		return err
	}
	return syncLogDirectory(dir)
}

func (w *retentionWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return os.ErrClosed
	}
	return w.file.Sync()
}
func (w *retentionWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.closed = true
		w.closeErr = errors.Join(w.file.Sync(), w.file.Close())
	}
	return w.closeErr
}
