package dnsstats

import (
	"slices"
	"sync"
	"testing"
)

type testCache Cache

func (c *testCache) Tag() string { return c.Name }
func (c *testCache) CacheCounters() (uint64, uint64, uint64) {
	return c.Queries, c.Hits, c.LazyHits
}

func TestCacheSamplingClear(t *testing.T) {
	for _, target := range []string{"stats", "all", "logs"} {
		t.Run(target, func(t *testing.T) {
			s := testStore(t, t.TempDir())
			a := &testCache{Name: "a"}
			b := &testCache{Name: "b"}
			s.RegisterCaches(a, b)
			a.Queries, a.Hits = 5, 4
			s.SampleCaches()
			// Both the already queued sample and the calls since that
			// sample belong to the period before clearing. Cache b hasn't
			// had a nonzero sample yet.
			a.Queries, a.Hits, a.LazyHits = 10, 8, 2
			b.Queries, b.Hits = 4, 3
			if err := s.Clear(target); err != nil {
				t.Fatal(err)
			}
			s.SampleCaches()
			want := []Cache{}
			if target == "logs" {
				want = []Cache{Cache(*a), Cache(*b)}
			}
			if got := summary(t, s).Caches; !slices.Equal(got, want) {
				t.Fatalf("first sample after clear: got %v, want %v", got, want)
			}
			a.Queries, a.Hits, a.LazyHits = 13, 10, 3
			s.SampleCaches()
			s.SampleCaches()
			want = []Cache{{Name: "a", Queries: 3, Hits: 2, LazyHits: 1}}
			if target == "logs" {
				want = []Cache{Cache(*a), Cache(*b)}
			}
			if got := summary(t, s).Caches; !slices.Equal(got, want) {
				t.Fatalf("new calls after clear: got %v, want %v", got, want)
			}
		})
	}
}

func TestCacheSamplingConcurrentClear(t *testing.T) {
	s := testStore(t, t.TempDir())
	c := &testCache{Name: "a"}
	s.RegisterCaches(c)
	for range 10 {
		c.Queries++
		c.Hits++
		var wg sync.WaitGroup
		wg.Go(s.SampleCaches)
		wg.Go(s.SampleCaches)
		err := s.Clear("stats")
		wg.Wait()
		if err != nil {
			t.Fatal(err)
		}
		// Whichever operation acquired the lock first, none of the
		// calls made before this iteration's clear may be reported.
		s.SampleCaches()
		if got := summary(t, s).Caches; len(got) != 0 {
			t.Fatalf("replayed a sample from before the clear: %v", got)
		}
	}
}
