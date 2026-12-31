package runtimehistory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestHistoryIsolation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := Open(dir)
	require.NoFileExists(t, filepath.Join(dir, "settings.yaml"))
	raw, observed := observer.New(zap.ErrorLevel)
	l := s.Attach(zap.New(raw)).Named("forward")
	l.Info("starting server", zap.String("addr", "private.example"))
	l.Debug("debug")
	l.Info("customer chosen name", zap.Uint32("uqid", 1), zap.String("qname", "private.example"))
	l.Warn("upstream err", zap.String("query", "private.example 172.16.1.1"), zap.String("addr", "https://private.example/my-token"))
	l.Error("invalid question name: private.example", zap.Binary("msg", []byte("secret")))
	l.Error("my-token", zap.String("client", "172.16.1.1"))
	require.Len(t, observed.All(), 2)
	require.NoError(t, s.Close())
	s = Open(dir)
	defer s.Close()
	all, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, all.Items, 4)
	require.Equal(t, defaults, all.Status.Active)
	for _, secret := range []string{"private.example", "172.16.1.1", "my-token", "secret", "customer", "debug"} {
		require.NotContains(t, fmt.Sprint(all.Items), secret)
	}
	page, err := s.Query(ctx, Filter{Level: "WARN", Component: "forward", Keyword: "STREAM"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "upstream err", page.Items[0].Message)
	none, err := s.Query(ctx, Filter{Level: "INFO", Keyword: "STREAM"})
	require.NoError(t, err)
	require.Empty(t, none.Items)
}

func TestArchiveLimitsAndExpiry(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Now().Truncate(time.Millisecond)
	s := open(dir, func() time.Time { return now })
	defer s.Close()
	_, err := s.Save(ctx, Settings{true, 7, 1}, "new", true)
	require.NoError(t, err)
	for n := 0; n < 100; n++ {
		for i := 0; i < 64; i++ {
			s.record(Entry{now.UnixMilli(), "WARN", "component", fmt.Sprintf("%05d%s", 64*n+i, strings.Repeat("x", 120))})
		}
		value, err := s.Status(ctx)
		require.NoError(t, err)
		require.Zero(t, value.Dropped)
		require.LessOrEqual(t, value.Bytes, int64(1<<20))
	}
	entries, err := os.ReadDir(filepath.Join(dir, "runtime-logs"))
	require.NoError(t, err)
	var total int64
	for _, entry := range entries {
		info, err := entry.Info()
		require.NoError(t, err)
		total += info.Size()
	}
	require.LessOrEqual(t, total, int64(1<<20))
	f := Filter{Limit: 17, Level: "WARN"}
	n := 6400
	for {
		p, err := s.Query(ctx, f)
		require.NoError(t, err)
		for _, item := range p.Items {
			n--
			require.Equal(t, fmt.Sprintf("%05d", n), item.Message[:5])
		}
		if p.NextCursor == "" {
			break
		}
		f.Cursor = p.NextCursor
	}
	require.Positive(t, n)
	require.Less(t, n, 6383)
	now = now.Add(time.Hour)
	s.record(Entry{now.UnixMilli(), "ERROR", "core", "later"})
	_, err = s.Status(ctx)
	require.NoError(t, err)
	now = now.Add(167 * time.Hour)
	p, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, "later", p.Items[0].Message)
	require.Empty(t, p.Status.Warning)
	now = now.Add(time.Hour)
	p, err = s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Empty(t, p.Items)
	require.Zero(t, p.Status.Bytes)
}

func TestSettingsUpdate(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.yaml")
	original := "# 中文备注\r\nother: 'untouched'\r\nruntime_logs:\r\n  enabled: true # keep\r\n  retention_days: 7\r\n  max_size_mib: 64\r\n"
	require.NoError(t, os.WriteFile(file, []byte(original), 0640))
	before, err := os.Stat(file)
	require.NoError(t, err)
	s := Open(dir)
	defer s.Close()
	st, err := s.Status(ctx)
	require.NoError(t, err)
	s.record(Entry{time.Now().UnixMilli(), "INFO", "core", "first"})
	opts := Settings{false, 3, 64}
	_, err = s.Save(ctx, opts, st.Version, false)
	require.ErrorIs(t, err, ErrConfirm)
	saved, err := s.Save(ctx, opts, st.Version, true)
	require.NoError(t, err)
	require.Equal(t, opts, saved.Settings)
	_, err = s.Save(ctx, defaults, st.Version, true)
	require.ErrorIs(t, err, ErrConflict)
	info, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, before.Mode().Perm(), info.Mode().Perm())
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, strings.NewReplacer("true", "false", ": 7", ": 3").Replace(original), string(data))
	s.record(Entry{time.Now().UnixMilli(), "INFO", "core", "ignored"})
	page, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.NoError(t, s.Clear(ctx))
	require.FileExists(t, file)
	require.NoError(t, s.Close())
	s = Open(dir)
	defer s.Close()
	st, err = s.Status(ctx)
	require.NoError(t, err)
	require.Equal(t, opts, st.Active)
	require.Zero(t, st.Bytes)
	require.NoError(t, os.WriteFile(file, append(data, '\n'), 0600))
	_, err = s.Save(ctx, defaults, saved.Version, true)
	require.ErrorIs(t, err, ErrConflict)
	newSt, err := s.Status(ctx)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(file, 0400))
	readOnly, err := s.Status(ctx)
	require.NoError(t, err)
	require.True(t, readOnly.ReadOnly)
	_, err = s.Save(ctx, defaults, newSt.Version, true)
	require.ErrorIs(t, err, ErrWrite)
}

func TestInvalidSettingsAndLockedDirectory(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	a := Open(dir)
	b := Open(dir)
	_, err := b.Status(ctx)
	require.ErrorIs(t, err, ErrUnavailable)
	require.NoError(t, b.Close())
	a.record(Entry{time.Now().UnixMilli(), "WARN", "core", "old"})
	require.NoError(t, a.Close())
	for _, body := range []string{"", "not yaml [", "runtime_logs: {enabled: bad}", "runtime_logs: {enabled: true, enabled: false}", "runtime_logs: {max_size_mib: -1}"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.yaml"), []byte(body), 0600))
		s := Open(dir)
		_, err := s.Query(ctx, Filter{})
		require.ErrorIs(t, err, ErrUnavailable)
		require.NoError(t, s.Close())
	}
	require.NoError(t, os.Remove(filepath.Join(dir, "settings.yaml")))
	s := Open(dir)
	defer s.Close()
	p, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
}

func TestRuntimeQueueClearAndOverflow(t *testing.T) {
	ctx := context.Background()
	s := Open(t.TempDir())
	defer s.Close()
	// Hold only the background writer, then fill the bounded queue. DNS
	// producers must return even when the writer cannot drain another event.
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = s.command(ctx, func() error { close(started); <-release; return nil })
		close(done)
	}()
	<-started
	for i := 0; i < cap(s.inbox)+3; i++ {
		s.record(Entry{time.Now().UnixMilli(), "INFO", "core", "first"})
	}
	close(release)
	<-done
	require.NoError(t, s.Clear(ctx))
	page, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.Equal(t, uint64(3), page.Status.Dropped)
}

func TestRuntimeNoStalePolicyOrHistory(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now().Truncate(time.Millisecond)
	s := open(dir, func() time.Time { return now })
	defer s.Close()
	s.record(Entry{now.UnixMilli(), "WARN", "core", "first"})
	status, err := s.Status(ctx)
	require.NoError(t, err)
	now = now.Add(72 * time.Hour)
	s.record(Entry{now.UnixMilli(), "ERROR", "core", "second"})
	status, err = s.Save(ctx, Settings{true, 2, 64}, status.Version, true)
	require.NoError(t, err)
	require.Equal(t, now.UnixMilli(), status.Oldest)
	_, err = s.Save(ctx, defaults, status.Version, true)
	require.NoError(t, err)
	page, err := s.Query(ctx, Filter{From: now.UnixMilli() - 1, To: now.UnixMilli() + 1})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	page, err = s.Query(ctx, Filter{Level: "WARN"})
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

func TestRuntimeDocument(t *testing.T) {
	for _, test := range []struct{ before, after string }{
		{"runtime_logs:\n  enabled: True # keep\nother: untouched\n", "runtime_logs:\n  enabled: True # keep\n  retention_days: 14\nother: untouched\n"},
		{"runtime_logs: {retention_days: 7, enabled: true}", "runtime_logs: {retention_days: 14, enabled: true}"},
		{"extra: true\n", "extra: true\nruntime_logs:\n  enabled: true\n  retention_days: 14\n  max_size_mib: 64\n"},
	} {
		d, err := parseDocument([]byte(test.before))
		require.NoError(t, err)
		n, err := d.patch(Settings{true, 14, 64})
		require.NoError(t, err)
		require.Equal(t, test.after, string(n.data))
	}
	d, err := parseDocument([]byte("runtime_logs:\r  enabled: true\r"))
	require.NoError(t, err)
	_, err = d.patch(Settings{true, 14, 64})
	require.ErrorIs(t, err, ErrConfig)
}

func TestRuntimeSettingsLinkAndFailedShrink(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := Open(dir)
	defer s.Close()
	s.record(Entry{time.Now().Add(-72 * time.Hour).UnixMilli(), "INFO", "core", "initial"})
	file := filepath.Join(dir, "settings.yaml")
	d, err := s.Save(ctx, defaults, "new", false)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(file, 0400))
	_, err = s.Save(ctx, Settings{false, 1, 1}, d.Version, true)
	require.ErrorIs(t, err, ErrWrite)
	data, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Equal(t, defaults, data.Status.Active)
	require.Len(t, data.Items, 1)
	require.NoError(t, os.Chmod(file, 0600))
	require.NoError(t, os.Rename(file, file+".other"))
	if err = os.Symlink(file+".other", file); err != nil {
		t.Skip("cannot create symbolic links")
	}
	_, err = s.Save(ctx, Settings{false, 1, 1}, d.Version, true)
	require.ErrorIs(t, err, ErrConfig)
	raw, err := os.ReadFile(file + ".other")
	require.NoError(t, err)
	require.Contains(t, string(raw), "enabled: true")
}

func TestRuntimeStorageFailure(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	defer s.Close()
	// Occupy the next segment path so creation fails without touching the file.
	path := filepath.Join(dir, "runtime-logs", "history-00000000000000000001.db")
	require.NoError(t, os.WriteFile(path, []byte("external data"), 0600))
	raw, observed := observer.New(zap.InfoLevel)
	logger := s.Attach(zap.New(raw))
	logger.Warn("upstream err")
	status, err := s.Status(context.Background())
	require.NoError(t, err)
	require.Len(t, observed.All(), 1)
	require.Equal(t, uint64(1), status.Dropped)
	require.NotEmpty(t, status.Warning)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "external data", string(data))
}

func TestRuntimeQueueAndShutdown(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	s := Open(dir)
	defer s.Close()
	l := s.Attach(zap.NewNop())
	l.Info("starting server")
	// After the command reaches the writer it must have a definite outcome.
	// A command canceled before joining the queue must never mutate state.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, s.Clear(canceled), context.Canceled)
	_, err := s.Save(canceled, Settings{false, 1, 1}, "new", true)
	require.ErrorIs(t, err, context.Canceled)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 100 {
				l.Warn("upstream err")
			}
		})
		group.Go(func() {
			_, _ = s.Query(ctx, Filter{Level: "WARN"})
		})
		group.Go(func() { _ = s.Close() })
	}
	group.Wait()
	require.NoError(t, s.Close())
	require.False(t, l.Core().Enabled(zap.WarnLevel))
	require.NoFileExists(t, filepath.Join(dir, "settings.yaml"))
	_, err = s.Status(ctx)
	require.ErrorIs(t, err, ErrUnavailable)
	reopened := Open(dir)
	defer reopened.Close()
	page, err := reopened.Query(ctx, Filter{Level: "INFO"})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
}

func TestRuntimeSwitchWithConcurrentEdits(t *testing.T) {
	s := Open(t.TempDir())
	defer s.Close()
	logger := s.Attach(zap.NewNop())
	ctx := t.Context()
	errs := make(chan error, 2)
	for _, days := range []int{8, 9} {
		go func() {
			_, err := s.Save(ctx, Settings{false, days, 64}, "new", false)
			errs <- err
		}()
	}
	require.ElementsMatch(t, []error{nil, ErrConflict}, []error{<-errs, <-errs})
	logger.Info("starting server")
	current, err := s.Status(ctx)
	require.NoError(t, err)
	require.False(t, current.Active.Enabled)
	_, err = s.Save(ctx, defaults, current.Version, true)
	require.NoError(t, err)
	logger.Info("file reloaded")
	page, err := s.Query(ctx, Filter{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, "file reloaded", page.Items[0].Message)
}

func TestRuntimeProtectsReplacedArchives(t *testing.T) {
	dir := t.TempDir()
	s := Open(dir)
	s.Attach(zap.NewNop()).Info("starting server")
	require.NoError(t, s.Close())

	s = Open(dir)
	defer s.Close()
	path := filepath.Join(dir, "runtime-logs", "history-00000000000000000001.db")
	require.NoError(t, os.Rename(path, path+".previous"))
	require.NoError(t, os.WriteFile(path, []byte("replacement"), 0600))
	_, err := s.Query(t.Context(), Filter{})
	require.ErrorIs(t, err, ErrUnavailable)
	require.ErrorIs(t, s.Clear(t.Context()), ErrUnavailable)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "replacement", string(data))
}
