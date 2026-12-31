package runtimehistory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type Status struct {
	Settings Settings `json:"settings"`
	Active   Settings `json:"active"`
	Version  string   `json:"version"`
	ReadOnly bool     `json:"readOnly,omitempty"`
	Bytes    int64    `json:"bytes"`
	Oldest   int64    `json:"oldest"`
	Dropped  uint64   `json:"dropped"`
	Warning  string   `json:"warning,omitempty"`
}

type request struct {
	event  Entry
	run    func() error
	result chan error
}

// The queue orders clear and settings changes with pending events. Logging
// never waits for a disk operation or for an administrator's search to finish.
type Store struct {
	path     string
	now      func() time.Time
	archive  archive
	settings Settings
	owner    *os.File
	inbox    chan request
	closed   chan struct{}
	stop     sync.Once
	sending  sync.RWMutex
	stopped  bool
	enabled  atomic.Bool
	dropped  atomic.Uint64
	warning  string
	closeErr error
}

func Open(dir string) *Store { return open(dir, time.Now) }

func open(dir string, now func() time.Time) *Store {
	s := &Store{path: filepath.Join(dir, "settings.yaml"), now: now}
	if dir == "" {
		return s
	}
	if err := s.init(dir); err != nil {
		if s.owner != nil {
			_ = s.owner.Close()
		}
		fmt.Fprintln(os.Stderr, "mosdns-x: runtime history unavailable; check settings.yaml and the runtime data directory:", err)
		return s
	}
	s.inbox = make(chan request, 2048)
	s.closed = make(chan struct{})
	s.enabled.Store(s.settings.Enabled)
	go s.run()
	return s
}

func (s *Store) init(dir string) error {
	base := filepath.Join(dir, "runtime-logs")
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(base)
	if err != nil || !fi.IsDir() {
		return ErrUnavailable
	}
	path := filepath.Join(base, ".lock")
	if info, e := os.Lstat(path); e == nil && !info.Mode().IsRegular() || e != nil && !os.IsNotExist(e) {
		return ErrUnavailable
	}
	s.owner, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err = lock(s.owner); err != nil {
		return err
	}
	// Read the policy only after taking ownership. A previous process may
	// have committed a change while this process was starting.
	d, err := readDocument(s.path)
	if err != nil {
		return err
	}
	s.settings = d.settings
	if err = s.archive.load(base); err != nil {
		return err
	}
	s.maintain()
	return nil
}

func (s *Store) cutoff() int64 {
	return s.now().Add(-time.Duration(s.settings.RetentionDays) * 24 * time.Hour).UnixMilli()
}

func (s *Store) record(e Entry) {
	if !s.enabled.Load() || !s.sending.TryRLock() {
		return
	}
	defer s.sending.RUnlock()
	if s.stopped {
		return
	}
	select {
	case s.inbox <- request{event: e}:
	default:
		s.dropped.Add(1)
	}
}

func (s *Store) command(ctx context.Context, fn func() error) error {
	if s == nil || s.inbox == nil {
		return ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	req := request{run: fn, result: make(chan error, 1)}
	s.sending.RLock()
	if s.stopped {
		s.sending.RUnlock()
		return ErrUnavailable
	}
	select {
	case s.inbox <- req:
	case <-ctx.Done():
		s.sending.RUnlock()
		return ctx.Err()
	}
	s.sending.RUnlock()
	// Once accepted, wait for a definite outcome, including on caller disconnect.
	return <-req.result
}

func (s *Store) run() {
	defer close(s.closed)
	defer s.enabled.Store(false)
	timer := time.NewTicker(250 * time.Millisecond)
	defer timer.Stop()
	cleanup := time.NewTicker(time.Minute)
	defer cleanup.Stop()
	const batchSize = 64
	batch := make([]Entry, 0, batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := s.archive.append(batch, s.settings.bytes()); err != nil {
			s.dropped.Add(uint64(len(batch)))
			s.warn("运行日志写入失败，请检查磁盘空间和目录权限。")
		}
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case r, ok := <-s.inbox:
			if !ok {
				flush()
				s.closeErr = errors.Join(s.archive.close(), s.owner.Close())
				return
			}
			if r.run != nil {
				flush()
				r.result <- r.run()
			} else if s.settings.Enabled {
				batch = append(batch, r.event)
				if len(batch) == batchSize {
					flush()
				}
			}
		case <-timer.C:
			flush()
		case <-cleanup.C:
			flush()
			s.maintain()
		}
	}
}

func (s *Store) warn(w string) {
	if s.warning != w {
		fmt.Fprintln(os.Stderr, "mosdns-x:", w)
	}
	s.warning = w
}

func (s *Store) maintain() {
	if err := s.archive.purge(s.cutoff(), s.settings.bytes()); err != nil {
		s.warn("运行日志清理未完成，请检查目录权限和磁盘空间，稍后会自动重试。")
	}
}

func (s *Store) Close() error {
	if s == nil || s.inbox == nil {
		return nil
	}
	s.stop.Do(func() {
		s.sending.Lock()
		s.stopped = true
		close(s.inbox)
		s.sending.Unlock()
		<-s.closed
	})
	return s.closeErr
}

func (s *Store) status() Status {
	return Status{Settings: s.settings, Active: s.settings, Bytes: s.archive.bytes, Oldest: s.archive.oldest(), Dropped: s.dropped.Load(), Warning: s.warning}
}

func (s *Store) Status(ctx context.Context) (out Status, err error) {
	err = s.command(ctx, func() error {
		d, e := readDocument(s.path)
		if e != nil {
			return e
		}
		out = s.status()
		out.Settings = d.settings
		out.Version = d.version
		out.ReadOnly = d.readOnly(s.path)
		if d.settings != s.settings {
			out.Warning += " 文件与当前策略不同。请重启加载手动修改，或确认后保存新设置。"
		}
		return nil
	})
	return
}

func (s *Store) Save(ctx context.Context, p Settings, version string, confirm bool) (out Status, err error) {
	if !p.valid() {
		return out, ErrInvalid
	}
	err = s.command(ctx, func() error {
		d, e := readDocument(s.path)
		if e != nil {
			return e
		}
		if d.version != version {
			return ErrConflict
		}
		if d.readOnly(s.path) {
			return ErrWrite
		}
		if !confirm && (p.RetentionDays < s.settings.RetentionDays || p.MaxSizeMiB < s.settings.MaxSizeMiB) {
			return ErrConfirm
		}
		next, e := d.patch(p)
		if e != nil {
			return e
		}
		// Widening a time window must not resurrect expired entries.
		if p.RetentionDays > s.settings.RetentionDays {
			if e = s.archive.purge(s.cutoff(), s.settings.bytes()); e != nil {
				return ErrWrite
			}
		}
		warning, e := d.replace(s.path, next)
		if e != nil {
			return e
		}
		s.settings = p
		s.enabled.Store(p.Enabled)
		s.warning = ""
		s.maintain()
		out = s.status()
		out.Warning += warning
		out.Version = next.version
		return nil
	})
	return
}

func (s *Store) Clear(ctx context.Context) error {
	return s.command(ctx, func() error {
		if err := s.archive.trim(0); err != nil {
			s.warn("运行历史未完全清空，请检查目录权限。")
			return err
		}
		s.warning = ""
		return nil
	})
}

func (s *Store) Query(ctx context.Context, f Filter) (out Page, err error) {
	if !f.valid() {
		return out, ErrFilter
	}
	err = s.command(ctx, func() error {
		s.maintain()
		out.Status = s.status()
		out.Items = []Entry{}
		return s.archive.search(ctx, f, s.cutoff(), &out)
	})
	return
}
