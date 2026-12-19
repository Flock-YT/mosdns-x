package dnsstats

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
)

// Benchmark the full read path after seeding the index (no fixture writes timed).
func BenchmarkSummaryHighCardinality(b *testing.B) {
	s, err := open(b.TempDir(), Settings{StatsDays: 30, LogDays: 7}, func() time.Time { return now })
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := range 100_000 {
		e := event(now.Add(-time.Duration(i%60)*time.Minute), "example-phone", fmt.Sprintf("%08d.cdn.example.org", i))
		if i%11 == 0 {
			e.RCode = "SERVFAIL"
		}
		s.Record(e)
		if i%2048 == 2047 {
			if err := s.command(request{}); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.command(request{}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		v, err := s.Summary(now.Add(-24*time.Hour), now.Add(time.Minute), "", "")
		if err != nil || v.Total != 100_000 || v.Failed != 9091 || len(v.Domains) != 100 || len(v.Failures) != 100 || v.Domains[99].Name != "00000099.cdn.example.org" || v.Failures[99].Name != "00001089.cdn.example.org" {
			b.Fatal(err, v.Total, v.Failed, v.Storage)
		}
	}
	b.StopTimer()
}

func TestDomainRankingAcrossSegments(t *testing.T) {
	s := testStore(t, t.TempDir())
	s.stats.maxSize = 1
	want := make([]Count, 100)
	for i := range want {
		want[i] = Count{fmt.Sprintf("host-%06d.test", i), 1}
	}
	for batch := range 12 {
		for i := range 1024 {
			s.Record(event(now.Add(-time.Duration(batch)*time.Hour), "pc", fmt.Sprintf("host-%06d.test", batch*1024+i)))
		}
		for i := range 4 {
			e := event(now.Add(-time.Duration(batch)*time.Hour), "pc", "top.example.org")
			if i == 1 {
				e.RCode = "SERVFAIL"
			}
			s.Record(e)
		}
		e := event(now.Add(-time.Duration(batch)*time.Hour), "phone", "fail.example.org")
		e.RCode = "SERVFAIL"
		s.Record(e)
		s.Record(e)
		if err := s.command(request{}); err != nil {
			t.Fatal(err)
		}
	}
	v := summary(t, s)
	if v.Storage.Dropped != 0 || v.Total != 12*(1024+6) || v.Failed != 36 || len(v.Domains) != 100 ||
		v.Domains[0] != (Count{"top.example.org", 48}) || v.Domains[1] != (Count{"fail.example.org", 24}) ||
		!slices.Equal(v.Domains[2:], want[:98]) || !slices.Equal(v.Failures, []Count{{"fail.example.org", 24}, {"top.example.org", 12}}) {
		t.Fatal(v.Storage, v.Total, v.Failed, v.Domains, v.Failures)
	}
	v, err := s.Summary(now.Add(-24*time.Hour), now.Add(time.Minute), "pc", ".test")
	if err != nil || v.Total != 12*1024 || !slices.Equal(v.Domains, want) || len(v.Failures) != 0 {
		t.Fatal(err, v.Total, v.Domains, v.Failures)
	}
}

func TestBoundedDomainRanking(t *testing.T) {
	// Each flush has 101 more popular names. Only the recurring name becomes
	// the overall winner. Force multiple levels of compaction with small runs.
	dir := t.TempDir()
	d := domainRanker{dir: dir, ctx: context.Background(), seed: maphash.MakeSeed()}
	defer func() {
		if err := d.close(); err != nil {
			t.Error(err)
		}
	}()
	const groups = mergeWidth*mergeWidth + 3
	for batch := range groups {
		for i := range 101 {
			name := fmt.Sprintf("only-%03d-%03d", batch, i)
			if err := d.add([]byte(name), 2, true); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.add([]byte("every.test"), 1, true); err != nil {
			t.Fatal(err)
		}
		if batch != groups-1 {
			if err := d.spill(); err != nil {
				t.Fatal(err)
			}
		}
	}
	var s Summary
	if err := d.finish(&s); err != nil {
		t.Fatal(err)
	}
	if len(s.Domains) != topLimit || s.Domains[0] != (Count{"every.test", groups}) || s.Domains[99] != (Count{"only-000-098", 2}) || !slices.Equal(s.Domains, s.Failures) {
		t.Fatal(s.Domains, s.Failures)
	}
	if runtime.GOOS != "windows" {
		if names, err := os.ReadDir(dir); err != nil || len(names) != 0 {
			t.Fatal(names, err)
		}
	}
}

func TestDomainRankingByteBudgetAndCancellation(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := domainRanker{dir: dir, ctx: ctx, seed: maphash.MakeSeed()}
	defer d.close()
	name := bytes.Repeat([]byte("a"), 1000)
	for i := range 400 {
		be.PutUint32(name, uint32(i))
		if err := d.add(name, 1, false); err != nil {
			t.Fatal(err)
		}
		if cap(d.names) > nameBudget || cap(d.rows) > maxDomains {
			t.Fatal(cap(d.names), cap(d.rows))
		}
	}
	if d.file == nil {
		t.Fatal("byte budget was not enforced")
	}
	cancel()
	if err := d.finish(&Summary{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
