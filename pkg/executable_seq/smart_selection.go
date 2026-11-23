package executable_seq

import (
	"math/rand"
	"sync"
	"time"
)

type smartLBResultBucket struct {
	second         int64
	success, total uint64
}
type smartLBBranch struct {
	results [60]smartLBResultBucket
	starts  []time.Time
}
type smartLBSelector struct {
	mu       sync.Mutex
	mode     string
	branches []smartLBBranch
	maxQPS   int
	anchor   time.Time
}

func (b *smartLBBranch) successRate(second int64) float64 {
	var good, total uint64
	for _, bucket := range b.results {
		if age := second - bucket.second; age >= 0 && age < 60 {
			good += bucket.success
			total += bucket.total
		}
	}
	if total == 0 {
		return 1
	}
	return float64(good) / float64(total)
}

func (s *smartLBSelector) selectBranch() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	second := int64(now.Sub(s.anchor) / time.Second)
	cutoff := now.Add(-time.Second)
	eligible := make([]int, 0, len(s.branches))
	for i := range s.branches {
		b := &s.branches[i]
		count := 0
		for count < len(b.starts) && !b.starts[count].After(cutoff) {
			count++
		}
		b.starts = b.starts[count:]
		if len(b.starts) < s.maxQPS {
			eligible = append(eligible, i)
		}
	}
	overflow := len(eligible) == 0
	if overflow {
		for i := range s.branches {
			eligible = append(eligible, i)
		}
	}
	index := eligible[0]
	if s.mode == "load" {
		if overflow {
			index = eligible[rand.Intn(len(eligible))]
		}
	} else {
		sum := 0.0
		for _, i := range eligible {
			sum += s.branches[i].successRate(second)
		}
		draw := rand.Float64()
		for _, i := range eligible {
			weight := 1 / float64(len(eligible))
			if sum > 0 {
				weight = 0.05*weight + 0.95*s.branches[i].successRate(second)/sum
			}
			index = i
			draw -= weight
			if draw < 0 {
				break
			}
		}
	}
	starts := s.branches[index].starts
	if len(starts) >= s.maxQPS {
		starts = starts[1:]
	}
	s.branches[index].starts = append(starts, now)
	return index, overflow
}
func (s *smartLBSelector) recordResult(i int, success bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	second := int64(time.Since(s.anchor) / time.Second)
	bucket := &s.branches[i].results[second%60]
	if bucket.second != second {
		*bucket = smartLBResultBucket{second: second}
	}
	bucket.total++
	if success {
		bucket.success++
	}
}
