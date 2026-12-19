package dnsstats

// CacheCounters exposes cumulative counters for one plugin instance.
// Queries include replays. Hits already include lazy hits.
type CacheCounters interface {
	Tag() string
	CacheCounters() (queries, hits, lazyHits uint64)
}

type cacheSource struct {
	counters CacheCounters
	previous Cache
}

// RegisterCaches connects the process-local counters before DNS listeners
// start. Counters start at zero and are never reset by clearing history.
func (s *Store) RegisterCaches(sources ...CacheCounters) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	for _, source := range sources {
		s.caches = append(s.caches, cacheSource{counters: source})
	}
}

// SampleCaches queues the change since the previous sample or explicit clear.
func (s *Store) SampleCaches() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.sampleCachesLocked(true)
}

func (s *Store) sampleCachesLocked(record bool) {
	at := s.now()
	for i := range s.caches {
		c := &s.caches[i]
		q, h, l := c.counters.CacheCounters()
		prev := c.previous
		c.previous = Cache{Queries: q, Hits: h, LazyHits: l}
		if record && c.previous != prev {
			s.RecordCache(at, Cache{
				Name: c.counters.Tag(), Queries: q - prev.Queries,
				Hits: h - prev.Hits, LazyHits: l - prev.LazyHits,
			})
		}
	}
}
