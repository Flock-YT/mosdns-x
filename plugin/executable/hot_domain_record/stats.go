package hot_domain_record

import (
	"math"
	"math/bits"
	"sort"
	"time"
)

type domainRecord struct {
	Name        string       `json:"name"`
	Requests    uint64       `json:"requests"`
	Count       float64      `json:"count"`
	LatencyMass float64      `json:"latency_mass"`
	UpdatedAt   time.Time    `json:"updated_at"`
	LastSeen    time.Time    `json:"last_seen"`
	BitmapEpoch int64        `json:"bitmap_epoch"`
	Clients     [2][4]uint64 `json:"clients"`
	ECS         [2][4]uint64 `json:"ecs"`
	Protected   bool         `json:"protected"`
}

func advanceRecord(r *domainRecord, now time.Time) {
	if !now.After(r.UpdatedAt) {
		return
	}
	factor := math.Exp2(-float64(now.Sub(r.UpdatedAt)) / float64(30*time.Minute))
	r.Count *= factor
	r.LatencyMass *= factor
	r.UpdatedAt = now
	epoch := now.Unix() / 900
	if epoch > r.BitmapEpoch {
		if epoch-r.BitmapEpoch == 1 {
			r.Clients[1] = r.Clients[0]
			r.ECS[1] = r.ECS[0]
		} else {
			r.Clients[1] = [4]uint64{}
			r.ECS[1] = [4]uint64{}
		}
		r.Clients[0] = [4]uint64{}
		r.ECS[0] = [4]uint64{}
		r.BitmapEpoch = epoch
	}
}
func bitmapCardinality(b [2][4]uint64) float64 {
	n := 0
	for i, word := range b[0] {
		n += bits.OnesCount64(word | b[1][i])
	}
	if n == 256 {
		return 256
	}
	return -256 * math.Log1p(-float64(n)/256)
}
func diversity(b [2][4]uint64) float64 {
	return math.Log1p(min(64, bitmapCardinality(b))) / math.Log(65)
}
func recordScore(r domainRecord) float64 {
	if r.Count <= 0 {
		return 0
	}
	return r.Count * (1 + .15*diversity(r.Clients) + .15*diversity(r.ECS)) * (1 + .2*min(1, max(0, r.LatencyMass/r.Count)))
}
func recordAlive(r domainRecord, now time.Time) bool {
	return now.Sub(r.LastSeen) <= 24*time.Hour && r.Count*math.Exp2(-float64(max(0, now.Sub(r.UpdatedAt)))/float64(30*time.Minute)) >= .01
}
func rankRecords(records []domainRecord, size int, now time.Time) []string {
	candidates := make([]domainRecord, 0, len(records))
	for _, r := range records {
		if r.Requests >= 2 && recordAlive(r, now) {
			advanceRecord(&r, now)
			candidates = append(candidates, r)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := recordScore(candidates[i]), recordScore(candidates[j])
		if a == b {
			return candidates[i].Name < candidates[j].Name
		}
		return a > b
	})
	names := make([]string, 0, min(size, len(candidates)))
	for _, r := range candidates[:min(len(candidates), size)] {
		names = append(names, r.Name)
	}
	return names
}
