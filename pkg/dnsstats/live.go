package dnsstats

import "sync"

// Include the current second and the nine preceding seconds. A query is
// assigned to its arrival second, even if a slower upstream completed later.
const liveSeconds = 10

type rateWindow struct {
	mu   sync.Mutex
	bins [liveSeconds]struct {
		second  int64
		count   uint64
		servers map[string]uint64
	}
}

func (r *rateWindow) add(second, now int64, server string) {
	// An excessively late response must not evict a newer bucket on wrap.
	if second <= now-liveSeconds || second > now {
		return
	}
	r.mu.Lock()
	b := &r.bins[uint64(second)%liveSeconds]
	if b.second != second {
		b.second = second
		b.count = 0
		clear(b.servers)
	}
	b.count++
	if server != "" {
		if b.servers == nil {
			b.servers = make(map[string]uint64)
		}
		b.servers[server]++
	}
	r.mu.Unlock()
}

func (r *rateWindow) qps(now int64, server string) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var total uint64
	for _, b := range r.bins {
		if b.second > now-liveSeconds && b.second <= now {
			if server == "" {
				total += b.count
			} else {
				total += b.servers[server]
			}
		}
	}
	return float64(total) / liveSeconds
}
