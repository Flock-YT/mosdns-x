package dnsstats

import "sync"

// Include the current second and the nine preceding seconds. A query is
// assigned to its arrival second, even if a slower upstream completed later.
const liveSeconds = 10

type rateWindow struct {
	mu   sync.Mutex
	bins [liveSeconds]struct {
		second int64
		count  uint64
	}
}

func (r *rateWindow) add(second, now int64) {
	// An excessively late response must not evict a newer bucket on wrap.
	if second <= now-liveSeconds || second > now {
		return
	}
	r.mu.Lock()
	b := &r.bins[uint64(second)%liveSeconds]
	if b.second != second {
		b.second = second
		b.count = 0
	}
	b.count++
	r.mu.Unlock()
}

func (r *rateWindow) qps(now int64) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var total uint64
	for _, b := range r.bins {
		if b.second > now-liveSeconds && b.second <= now {
			total += b.count
		}
	}
	return float64(total) / liveSeconds
}
