package dnsstats

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func withClock(t *testing.T, dir string, settings Settings, clock *atomic.Int64) *Store {
	t.Helper()
	s, err := open(dir, settings, func() time.Time { return time.Unix(0, clock.Load()) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestExtensionDoesNotRestoreExpiredData(t *testing.T) {
	dir := t.TempDir()
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	initial := Settings{LogDays: 1, StatsDays: 1, LogEnabled: true}
	s := withClock(t, dir, initial, &clock)
	// The next minute is within the five-minute window between cleanups.
	// Check [cutoff, end) to the nanosecond for logs, and the corresponding
	// whole-minute cutoff for query, rejection and cache aggregates.
	later := now.Truncate(time.Minute).Add(time.Minute)
	oldest := later.Add(-24 * time.Hour)
	for _, at := range []time.Time{oldest.Add(-time.Nanosecond), oldest} {
		s.Record(event(at, "a", "cutoff.example"))
		s.Record(Event{Time: at, Rejected: true})
		s.RecordCache(at, Cache{Name: "resolver", Queries: 1})
	}
	initial.LogEnabled = false
	s.SetSettings(initial)
	s.Record(event(now, "a", "paused.example"))
	if len(logs(t, s)) != 2 || summary(t, s).Total != 3 {
		t.Fatal("expected both boundary events to be retained initially")
	}
	clock.Store(later.UnixNano())
	check := func(s *Store) {
		t.Helper()
		rows := logs(t, s)
		v := summary(t, s)
		if len(rows) != 1 || rows[0].Time != oldest.Unix() || v.Total != 2 || v.Rejected != 1 || len(v.Caches) != 1 || v.Caches[0].Queries != 1 {
			t.Fatalf("expired or paused data resurfaced: logs=%+v total=%d rejected=%d caches=%v", rows, v.Total, v.Rejected, v.Caches)
		}
	}
	check(s)
	next := Settings{LogDays: 7, StatsDays: 30, LogEnabled: true}
	var saved Settings
	if err := s.UpdateSettings(next, func() error { saved = next; return nil }); err != nil {
		t.Fatal(err)
	}
	if saved != next {
		t.Fatal("retention change not persisted")
	}
	check(s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	check(withClock(t, dir, saved, &clock))
}

// Replace an inactive segment with a non-empty directory. Both unlinking a
// whole segment and opening one to expire rows fail, including as root.
func blockSegment(t *testing.T, a *archive, at time.Time) func() {
	t.Helper()
	path := filepath.Join(a.dir, filename(a.period(at), 0))
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	dummy := filepath.Join(path, "block")
	if err := os.WriteFile(dummy, nil, 0600); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(dummy); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".saved", path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMixedRetentionChangeIsOrdered(t *testing.T) {
	for _, kind := range []string{"logs", "stats"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			var clock atomic.Int64
			clock.Store(now.UnixNano())
			prev := Settings{LogDays: 2, StatsDays: 2, LogEnabled: true}
			s := withClock(t, dir, prev, &clock)
			next := Settings{LogDays: 4, StatsDays: 1, LogEnabled: false}
			a := s.logs
			if kind == "stats" {
				a = s.stats
				next.LogDays, next.StatsDays = 1, 4
			}
			edge := now.Add(-48*time.Hour + time.Second)
			for _, at := range []time.Time{edge, now.Add(-36 * time.Hour), now} {
				s.Record(event(at, "a", "test.example"))
				if err := s.command(request{}); err != nil {
					t.Fatal(err)
				}
			}
			clock.Store(now.Add(time.Minute).UnixNano())
			restore := blockSegment(t, a, edge)
			persisted := false
			err := s.UpdateSettings(next, func() error { persisted = true; return nil })
			restore()
			if err == nil || persisted || s.opts != prev || s.storage().LastError == "" {
				t.Fatalf("failed purge accepted: err=%v persisted=%v policy=%+v", err, persisted, s.opts)
			}
			failure := errors.New("config write failed")
			err = s.UpdateSettings(next, func() error { return failure })
			if !errors.Is(err, failure) || s.opts != prev || len(logs(t, s)) != 2 || summary(t, s).Total != 2 {
				t.Fatal("a failed configuration write shortened the other window", err)
			}
			if err := s.UpdateSettings(next, func() error { persisted = true; return nil }); err != nil {
				t.Fatal(err)
			}
			if !persisted {
				t.Fatal("retry did not persist the policy")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = withClock(t, dir, next, &clock)
			logCount, statCount := len(logs(t, s)), summary(t, s).Total
			if kind == "logs" && (logCount != 2 || statCount != 1) || kind == "stats" && (logCount != 1 || statCount != 2) {
				t.Fatalf("unexpected mixed window after restart: logs %d stats %d", logCount, statCount)
			}
		})
	}
}

func TestShorterPolicyStillHidesDataAfterFailedCleanup(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	at := now.Add(-48 * time.Hour)
	s.Record(event(at, "a", "expired.example"))
	if err := s.command(request{}); err != nil {
		t.Fatal(err)
	}
	s.Record(event(now, "a", "retained.example"))
	if err := s.command(request{}); err != nil {
		t.Fatal(err)
	}
	restore := blockSegment(t, s.logs, at)
	short := Settings{LogDays: 1, StatsDays: 1, LogEnabled: false}
	if err := s.UpdateSettings(short, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(logs(t, s)) != 1 || summary(t, s).Total != 1 || s.storage().LastError == "" {
		t.Fatal("shorter policy must take effect even before deletion succeeds")
	}
	if err := s.UpdateSettings(Settings{LogDays: 7, StatsDays: 7}, nil); err == nil {
		t.Fatal("widened despite previous cleanup failure")
	}
	restore()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	s = withClock(t, dir, short, &clock)
	s.SetSettings(Settings{LogDays: 7, StatsDays: 7})
	if len(logs(t, s)) != 1 || summary(t, s).Total != 1 {
		t.Fatal("previously hidden data reappeared after restart")
	}
}
