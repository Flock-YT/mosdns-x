package dnsstats

import (
	"fmt"
	"testing"
	"time"
)

// Use the same synthetic data and public query path on both sides of an upgrade.
// Seed in batches so the benchmark measures reads, not queue saturation.
func BenchmarkLogFilters(b *testing.B) {
	for _, window := range []struct {
		label      string
		step, span time.Duration
	}{
		{"24h", time.Second, 24 * time.Hour},
		{"7d", 12 * time.Second, 7 * 24 * time.Hour},
	} {
		b.Run(window.label, func(b *testing.B) { benchmarkLogWindow(b, window.step, window.span) })
	}
}

func benchmarkLogWindow(b *testing.B, step, span time.Duration) {
	s, err := open(b.TempDir(), Settings{}, func() time.Time { return now })
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := range 50000 {
		e := event(now.Add(-time.Duration(i)*step), fmt.Sprintf("user-%04d", i%2000), fmt.Sprintf("host-%04d.example", i%5000))
		e.ServerID = fmt.Sprintf("srv-%03d", i%100)
		e.Details = &LogDetails{ClientIP: "192.0.2.2"}
		s.Record(e)
		if i%2048 == 2047 {
			if err := s.command(request{}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.command(request{}); err != nil || s.storage().Dropped != 0 {
		b.Fatal(err, s.storage())
	}
	for _, tc := range []struct {
		name  string
		scope Scope
		count int
	}{
		{"latest", Scope{}, 50},
		{"user", Scope{UserID: "user-0022"}, 25},
		{"domain", Scope{Domain: "=host-0123.example"}, 10},
		{"server", Scope{ServerID: "srv-002"}, 50},
		{"absent", Scope{Domain: "missing"}, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				page, err := s.LogsFor(b.Context(), now.Add(-span), now.Add(time.Minute), tc.scope, "", "", "", 50)
				if err != nil || len(page.Items) != tc.count {
					b.Fatal(err, len(page.Items))
				}
			}
		})
	}
}
