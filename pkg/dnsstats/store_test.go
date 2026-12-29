package dnsstats

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 19, 11, 22, 33, 0, time.UTC)

func testStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := open(dir, Settings{}, func() time.Time { return now })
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

func event(at time.Time, user, domain string) Event {
	return Event{Time: at, Domain: domain, UserID: user, Protocol: "DoH", Type: "A", RCode: "NOERROR", Latency: time.Millisecond}
}

func summary(t *testing.T, s *Store) Summary {
	t.Helper()
	v, err := s.Summary(now.Add(-8*24*time.Hour), now.Add(time.Minute), "", "")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func logs(t *testing.T, s *Store) []LogItem {
	t.Helper()
	v, err := s.Logs(now.Add(-8*24*time.Hour), now.Add(time.Minute), "", "", "", "", "", 200)
	if err != nil {
		t.Fatal(err)
	}
	return v.Items
}

func TestSummary(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	first := now.Truncate(time.Hour)
	for i := 0; i < 18; i++ {
		s.Record(event(first, "alpha", "Example.COM."))
	}
	e := event(first.Add(2*time.Minute), "alpha", "one.example.com")
	e.Type = "AAAA"
	e.Protocol = "DoH3"
	e.RCode = "SERVFAIL"
	e.Latency = 7 * time.Millisecond
	s.Record(e)
	e = event(first.Add(3*time.Minute), "beta", "two.example.com")
	e.RCode = "NXDOMAIN"
	e.Latency = 95 * time.Millisecond
	s.Record(e)
	s.Record(Event{Rejected: true, UserID: "raw-token", Domain: "raw-path"})
	s.Record(Event{Malformed: true, Domain: "bad-message"})
	s.RecordCache(first, Cache{"cache-B", 3, 2, 1})
	s.RecordCache(first, Cache{"cache-B", 4, 3, 0})
	s.RecordCache(first, Cache{Name: "cache-A"})
	s.Record(event(first.Add(-time.Second), "other", "outside.test"))
	s.Record(event(first.Add(time.Hour), "other", "exclusive.test"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	v, err := s.Summary(first, first.Add(time.Hour), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Total != 20 || v.Active != 2 || v.Failed != 1 || v.Rejected != 1 || v.Malformed != 1 || v.AvgMs != 6 || v.P95Ms != 7 {
		t.Fatalf("bad summary %+v", v)
	}
	if len(v.Trend) != 60 || v.Trend[0].Total != 18 || v.Trend[1].Total != 0 || v.Trend[2].Failed != 1 || v.Trend[22].Rejected != 1 {
		t.Fatalf("trend %+v", v.Trend)
	}
	if !slices.Equal(v.Domains, []Count{{"example.com", 18}, {"one.example.com", 1}, {"two.example.com", 1}}) ||
		!slices.Equal(v.Users, []Count{{"alpha", 19}, {"beta", 1}}) || !slices.Equal(v.Failures, []Count{{"one.example.com", 1}}) || !slices.Equal(v.RCodes, []Count{{"NOERROR", 18}, {"NXDOMAIN", 1}, {"SERVFAIL", 1}}) || v.Types[0] != (Count{"A", 19}) || v.Protocols[1] != (Count{"DoH3", 1}) {
		t.Fatalf("incorrect rankings %+v", v)
	}
	if len(v.Heatmap) != 168 || v.Heatmap[int(first.Local().Weekday())*24+first.Local().Hour()].Count == 0 {
		t.Fatal("invalid heatmap")
	}
	if !slices.Equal(v.Caches, []Cache{{Name: "cache-A"}, {"cache-B", 7, 5, 1}}) {
		t.Fatalf("cache deltas %+v", v.Caches)
	}
	if v.Storage.Bytes <= 0 || v.Storage.LastError != "" || v.Storage.Dropped != 0 {
		t.Fatal(v.Storage)
	}
	filtered, err := s.Summary(first.Add(time.Second), first.Add(time.Hour), "alpha", "=EXAMPLE.com.")
	if err != nil || filtered.Total != 18 || filtered.Active != 1 || filtered.Rejected != 1 || filtered.Malformed != 1 || !slices.Equal(filtered.Caches, v.Caches) {
		t.Fatalf("filter: totals=%d %v", filtered.Total, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		for _, forbidden := range []string{"raw-token", "raw-path", "bad-message"} {
			if bytes.Contains(data, []byte(forbidden)) {
				t.Errorf("sensitive field persisted in %s", path)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLogCursorAndRotation(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	s.logs.maxSize = 1
	s.stats.maxSize = 1
	start := now.Truncate(time.Hour)
	for i, dt := range []time.Duration{0, 5, 5, -11, 3, 4, 1, 4} {
		s.Record(event(start.Add(dt*time.Second), "a", fmt.Sprintf("host%d.example.com", i)))
		s.Record(event(start, "b", "ignore.me"))
		if err := s.command(request{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if got := summary(t, s).Total; got != 16 {
		t.Fatal(got)
	}
	var results []string
	cursor := ""
	for i := 0; i < 10; i++ {
		v, err := s.Logs(start.Add(-time.Minute), start.Add(time.Minute), "a", "Example.", "a", "noerror", cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range v.Items {
			if item.LatencyMs != 1 || item.Protocol != "DoH" || item.UserID != "a" {
				t.Fatalf("bad log %+v", item)
			}
			results = append(results, item.Domain)
		}
		if v.NextCursor == "" {
			break
		}
		if i == 0 {
			s.Record(event(start.Add(9*time.Second), "a", "concurrent.example.com"))
		}
		cursor = v.NextCursor
	}
	expect := []string{"host2.example.com", "host1.example.com", "host7.example.com", "host5.example.com", "host4.example.com", "host6.example.com", "host0.example.com", "host3.example.com"}
	if !slices.Equal(results, expect) {
		t.Fatalf("cursor order %v", results)
	}
	p, err := s.Logs(start, start.Add(5*time.Second), "a", "=Host7.example.COM.", "", "", "", 0)
	if err != nil || len(p.Items) != 1 || p.Items[0].Time != start.Unix()+4 {
		t.Fatal(p, err)
	}
	if _, err := s.Logs(start, now, "", "", "", "", "!!", 1); !errors.Is(err, ErrInvalidCursor) {
		t.Fatal(err)
	}
}

func TestIndependentRetentionAndClear(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	for _, dt := range []time.Duration{6 * 24 * time.Hour, 24*time.Hour + time.Minute, 24 * time.Hour, 24*time.Hour - time.Minute, 0} {
		s.Record(event(now.Add(-dt), "a", dt.String()+".example"))
	}
	s.SetSettings(Settings{LogDays: 1, StatsDays: 3, LogEnabled: false})
	s.Record(event(now, "a", "paused.example"))
	if got := len(logs(t, s)); got != 3 {
		t.Fatal(got)
	}
	if got := summary(t, s).Total; got != 5 {
		t.Fatal(got)
	}
	s.SetSettings(Settings{LogDays: 7, StatsDays: 1, LogEnabled: true})
	if got := len(logs(t, s)); got != 3 {
		t.Fatal(got)
	}
	if got := summary(t, s).Total; got != 4 {
		t.Fatal(got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	if got := len(logs(t, s)); got != 3 {
		t.Fatalf("logs restored after expiry: %d", got)
	}
	if got := summary(t, s).Total; got != 4 {
		t.Fatalf("stats restored after expiry: %d", got)
	}
	s.Record(event(now, "a", "before-clear.example"))
	if err := s.Clear("logs"); err != nil {
		t.Fatal(err)
	}
	s.Record(event(now, "a", "after-clear.example"))
	if got := logs(t, s); len(got) != 1 || got[0].Domain != "after-clear.example" {
		t.Fatal(got)
	}
	if got := summary(t, s).Total; got != 6 {
		t.Fatal(got)
	}
	if err := s.Clear("stats"); err != nil {
		t.Fatal(err)
	}
	if len(logs(t, s)) != 1 || summary(t, s).Total != 0 {
		t.Fatal("clear stats")
	}
	if err := s.Clear("unknown"); err == nil {
		t.Fatal("unexpected clear target accepted")
	}
	if err := s.Clear("all"); err != nil {
		t.Fatal(err)
	}
	if summary(t, s).Storage.Bytes != 0 || len(logs(t, s)) > 0 {
		t.Fatal("clear all")
	}
}

func TestConcurrentShutdownAndPressure(t *testing.T) {
	s := testStore(t, t.TempDir())
	s.stats.mu.Lock()
	for i := 0; i < queueSize+batchSize+1; i++ {
		s.Record(event(now, "c", "query.example"))
	}
	s.stats.mu.Unlock()
	v := summary(t, s)
	if v.Storage.Dropped == 0 || v.Storage.LastDrop != now.Unix() || v.Total+v.Storage.Dropped != queueSize+batchSize+1 {
		t.Fatal(v.Storage, v.Total)
	}
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 10 {
				s.Record(event(now, "c", "example.org"))
				switch i {
				case 0:
					s.SetSettings(Settings{LogDays: 1, StatsDays: 10, LogEnabled: j%2 == 0})
				case 1:
					_, _ = s.Summary(now.Add(-time.Hour), now.Add(time.Minute), "", "")
				case 2:
					_, _ = s.Logs(now.Add(-time.Hour), now.Add(time.Minute), "", "", "", "", "", 10)
				case 3:
					_ = s.Clear("all")
				}
			}
		})
	}
	wg.Go(func() { _ = s.Close() })
	wg.Wait()
	s.Record(event(now, "closed", "query.example"))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Clear("all"); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}

func TestWriteErrorIsVisibleAndSanitized(t *testing.T) {
	s := testStore(t, t.TempDir())
	if err := os.Remove(s.logs.dir); err != nil {
		t.Fatal(err)
	}
	s.Record(event(now, "c", "secret.example"))
	v := summary(t, s)
	if v.Total != 1 || v.Storage.Dropped != 1 || v.Storage.LastError == "" || strings.Contains(v.Storage.LastError, s.dir) || strings.Contains(v.Storage.LastError, "secret") {
		t.Fatal(v.Storage)
	}
}

func TestWindowBoundariesAndCancelledReads(t *testing.T) {
	s := testStore(t, t.TempDir())
	start := now.Truncate(time.Hour)
	s.Record(event(start, "c", "early.test"))
	s.Record(event(start.Add(30*time.Second), "c", "middle.test"))
	s.Record(event(start.Add(time.Minute), "c", "late.test"))
	s.Record(event(start.Add(time.Minute-time.Nanosecond), "c", "last.test"))
	res, err := s.Summary(start.Add(10*time.Second), start.Add(59*time.Second), "", "")
	if err != nil || res.Total != 3 || len(res.Trend) != 1 {
		t.Fatal(err, res.Total)
	}
	rows, err := s.Logs(start.Add(10*time.Second), start.Add(59*time.Second), "", "", "", "", "", 50)
	if err != nil || len(rows.Items) != 1 || rows.Items[0].Domain != "middle.test" {
		t.Fatal(err, rows)
	}
	res, err = s.Summary(start, start, "", "")
	if err != nil || res.Total != 0 || len(res.Trend) != 0 {
		t.Fatal(err, res.Total)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = s.SummaryContext(ctx, start, now, "", ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = s.LogsContext(ctx, start, now, "", "", "", "", "", 10); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if summary(t, s).Storage.LastError != "" {
		t.Fatal("a cancelled request is not a storage fault")
	}
}

func TestPruneWithinLongSegment(t *testing.T) {
	s := testStore(t, t.TempDir())
	// Force the boundary through the middle of a segment with more than a
	// cleanup chunk of unique keys, including multiple internal B-tree pages.
	start := now.Add(-24 * time.Hour)
	for i := range 4200 {
		s.Record(event(start.Add(-2*time.Minute), "c", fmt.Sprintf("host-%06d.test", i)))
	}
	for i := range 110 {
		s.Record(event(start, fmt.Sprintf("user-%04d", i), fmt.Sprintf("kept-%03d.test", i)))
	}
	s.SetSettings(Settings{StatsDays: 1, LogDays: 1, LogEnabled: true})
	s.SetSettings(Settings{StatsDays: 30, LogDays: 7, LogEnabled: true})
	v := summary(t, s)
	if v.Total != 110 || len(v.Domains) != 100 || v.Active != 110 || len(v.Users) != 110 || v.Domains[99].Name != "kept-099.test" || v.Storage.LastError != "" {
		t.Fatal(v.Total, v.Active, v.Storage)
	}
	if n := len(logs(t, s)); n != 110 {
		t.Fatal(n)
	}
}

func TestConcurrentScansAndWrites(t *testing.T) {
	s := testStore(t, t.TempDir())
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Go(func() {
			for i := range 20 {
				for j := range 20 {
					e := event(now.Add(-time.Duration(j)*time.Minute), fmt.Sprint(g), fmt.Sprintf("%d-%d.example", i, j))
					s.Record(e)
				}
				if g%2 == 0 {
					if _, err := s.Summary(now.Add(-time.Hour), now.Add(time.Minute), "", ""); err != nil {
						t.Error(err)
						return
					}
				} else {
					if _, err := s.Logs(now.Add(-time.Hour), now.Add(time.Minute), "", "", "", "", "", 15); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	v := summary(t, s)
	if v.Total != 1600 || v.Active != 4 || v.Storage.Dropped != 0 {
		t.Fatal(v.Total, v.Active, v.Storage)
	}
}

func TestLiveQPS(t *testing.T) {
	dir := t.TempDir()
	var clock atomic.Int64
	clock.Store(now.Unix())
	s, err := open(dir, Settings{}, func() time.Time { return time.Unix(clock.Load(), 0) })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(want float64) {
		t.Helper()
		v, err := s.Summary(now.Add(-100*24*time.Hour), now.Add(-99*24*time.Hour), "absent", "other.domain")
		if err != nil || v.Total != 0 || v.LiveQPS != want {
			t.Fatalf("want %.1f live QPS, got %.1f, error %v", want, v.LiveQPS, err)
		}
	}
	check(0)
	s.Record(event(time.Time{}, "a", "one.test"))
	e := event(now.Add(-9*time.Second), "b", "two.test")
	e.RCode = "SERVFAIL"
	s.Record(e)
	s.Record(event(now.Add(-10*time.Second), "a", "stale.test"))
	s.Record(event(now.Add(time.Second), "b", "future.test"))
	s.Record(Event{UserID: "a", Rejected: true})
	s.Record(Event{UserID: "a", Malformed: true})
	s.RecordCache(now, Cache{Name: "cache", Queries: 19})
	check(0.2)
	clock.Add(1)
	check(0.1)
	for range 11 {
		s.Record(event(time.Time{}, "c", "three.test"))
	}
	check(1.2)
	clock.Add(9)
	check(1.1)
	clock.Add(1)
	check(0)
	s.Record(event(time.Time{}, "d", "four.test"))
	check(0.1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := summary(t, testStore(t, dir)).LiveQPS; got != 0 {
		t.Fatalf("historical events contributed to live QPS: %v", got)
	}
}

func TestLogDetailsMixedVersions(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	legacy := event(now.Add(-time.Second), "user", "mixed.example")
	s.Record(legacy)
	current := event(now, "user", legacy.Domain)
	current.Details = &LogDetails{
		ClientIP: "192.0.2.7", IncomingECS: "192.0.2.0/24",
		Forwarded: true, UpstreamECS: "2001:db8::/48",
		Upstreams: []string{"dns.example.org:443", "[2001:db8::9]:853"},
		Answers:   []Answer{{Name: "mixed.example.", Type: "AAAA", Value: "2001:db8::3", TTL: 23}},
	}
	s.Record(current)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, dir)
	page, err := s.Logs(now.Add(-time.Minute), now.Add(time.Minute), "user", "=mixed.example", "a", "noerror", "", 1)
	if err != nil || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatal(page, err)
	}
	got := page.Items[0]
	if got.LatencyMs != 1 || got.Details == nil || got.Details.ClientIP != current.Details.ClientIP ||
		!got.Details.Forwarded || got.Details.UpstreamECS != current.Details.UpstreamECS ||
		!slices.Equal(got.Details.Upstreams, current.Details.Upstreams) ||
		!slices.Equal(got.Details.Answers, current.Details.Answers) {
		t.Fatalf("lost details: %+v", got.Details)
	}
	page, err = s.Logs(now.Add(-time.Minute), now.Add(time.Minute), "user", "=mixed.example", "a", "noerror", page.NextCursor, 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Details != nil || page.Items[0].LatencyMs != 1 {
		t.Fatal(page, err)
	}
	if err := s.Clear("logs"); err != nil {
		t.Fatal(err)
	}
	if len(logs(t, s)) != 0 || summary(t, s).Total != 2 {
		t.Fatal("clear affected summary")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(filepath.Join(dir, "stats"), func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		for _, private := range []string{current.Details.ClientIP, current.Details.IncomingECS, current.Details.UpstreamECS, current.Details.Answers[0].Value, current.Details.Upstreams[0]} {
			if bytes.Contains(data, []byte(private)) {
				t.Errorf("log details present in aggregate file %s", path)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
