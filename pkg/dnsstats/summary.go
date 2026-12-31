package dnsstats

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/maphash"
	"os"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type Count struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}
type Point struct {
	Time     int64  `json:"time"`
	Total    uint64 `json:"total"`
	Failed   uint64 `json:"failed"`
	Rejected uint64 `json:"rejected"`
}
type Heat struct {
	Day   int    `json:"day"`
	Hour  int    `json:"hour"`
	Count uint64 `json:"count"`
}
type Summary struct {
	Upstreams []UpstreamRow `json:"upstreams"`
	Total     uint64        `json:"total"`
	LiveQPS   float64       `json:"liveQps"`
	Active    int           `json:"active"`
	Failed    uint64        `json:"failed"`
	Rejected  uint64        `json:"rejected"`
	Malformed uint64        `json:"malformed"`
	AvgMs     float64       `json:"avgMs"`
	P95Ms     float64       `json:"p95Ms"`
	Trend     []Point       `json:"trend"`
	Users     []Count       `json:"users"`
	Domains   []Count       `json:"domains"`
	Failures  []Count       `json:"failures"`
	Types     []Count       `json:"types"`
	RCodes    []Count       `json:"rcodes"`
	Protocols []Count       `json:"protocols"`
	Heatmap   []Heat        `json:"heatmap"`
	Caches    []Cache       `json:"caches"`
	Storage   Storage       `json:"storage"`
}

const (
	query byte = iota
	rejection
	malformed
	cache
)

// Minute aggregates retain enough information for user/domain filtering,
// but no event timestamps or addresses. A sparse latency histogram can be
// merged across minute, user or domain boundaries (unlike per-row p95s).
// Bins are rounded up to 0.01 ms through 10 ms, 0.1 ms through 100 ms,
// 1 ms through a second and 10 ms thereafter.
func latencyBin(d time.Duration) uint32 {
	step := 10 * time.Microsecond
	switch {
	case d > time.Second:
		step = 10 * time.Millisecond
	case d > 100*time.Millisecond:
		step = time.Millisecond
	case d > 10*time.Millisecond:
		step = 100 * time.Microsecond
	}
	d = min(d, time.Hour)
	return uint32((d + step - 1) / step * step / time.Microsecond)
}

var be = binary.BigEndian

func addField(v []byte, n int, increment uint64) {
	be.PutUint64(v[n:], be.Uint64(v[n:])+increment)
}

func writeStats(b *bolt.Bucket, _ uint32, events []record) error {
	b.FillPercent = .85
	for _, e := range events {
		k := stamp(e.Time.Truncate(time.Minute))
		width := 8
		switch {
		case e.Rejected:
			k = append(append(k, rejection), e.ServerID...)
		case e.Malformed:
			k = append(append(k, malformed), e.ServerID...)
		case e.cache.Name != "":
			k = append(append(k, cache), e.cache.Name...)
			width = 24
		default:
			k = append(append(k, query), dimensions(e.Event)...)
			width = 16
		}
		v := bytes.Clone(b.Get(k))
		if v == nil {
			v = make([]byte, width)
		}
		if len(v) < width {
			return errCorrupt
		}
		switch k[8] {
		case cache:
			addField(v, 0, e.cache.Queries)
			addField(v, 8, e.cache.Hits)
			addField(v, 16, e.cache.LazyHits)
		case query:
			addField(v, 0, 1)
			addField(v, 8, uint64(e.Latency))
			if (len(v)-16)%8 != 0 {
				return errCorrupt
			}
			bin := latencyBin(e.Latency)
			i := 16
			for i < len(v) && be.Uint32(v[i:]) != bin {
				i += 8
			}
			if i == len(v) {
				v = be.AppendUint32(v, bin)
				v = be.AppendUint32(v, 1)
			} else {
				be.PutUint32(v[i+4:], be.Uint32(v[i+4:])+1)
			}
		default:
			addField(v, 0, 1)
		}
		if err := b.Put(k, v); err != nil {
			return err
		}
	}
	return nil
}

// Fields are borrowed from the current bbolt read transaction. Allocate an
// owned string only when the dimension is first encountered.
type counts map[string]*uint64

func (m counts) add(key []byte, n uint64) {
	v := m[string(key)]
	if v == nil {
		v = new(uint64)
		m[string(key)] = v
	}
	*v += n
}

func (m counts) rank(limit int) []Count {
	out := make([]Count, 0, min(len(m), limit))
	if len(m) > limit {
		for k, n := range m {
			out = offer(out, []byte(k), *n, limit)
		}
		return out
	}
	for k, n := range m {
		out = append(out, Count{k, *n})
	}
	slices.SortFunc(out, compareCounts)
	return out
}

type aggregate struct {
	Summary
	from, step                      int64
	match                           filter
	elapsed                         float64
	users, types, rcodes, protocols counts
	domains                         domainRanker
	heat                            [7][24]uint64
	latency                         map[uint32]uint64
	cache                           map[string]Cache
}

func stepSeconds(seconds int64) int64 {
	const day = 24 * 3600
	switch {
	case seconds <= 2*3600:
		return 60
	case seconds <= day:
		return 600
	case seconds <= 7*day:
		return 3600
	case seconds <= 31*day:
		return 6 * 3600
	case seconds <= 180*day:
		return day
	default:
		return ((seconds + 180*day - 1) / (180 * day)) * day
	}
}

func (a *aggregate) collect(k, v []byte) error {
	if len(k) < 9 || len(v) < 8 {
		return errCorrupt
	}
	t := int64(be.Uint64(k)) / int64(time.Second)
	i := (t - a.from) / a.step
	if i < 0 || i >= int64(len(a.Trend)) {
		return errCorrupt
	}
	point := &a.Trend[i]
	n := be.Uint64(v)
	// Anonymous counters have a server but no user or domain dimensions.
	if (k[8] == rejection || k[8] == malformed) && a.match.server != "" && string(k[9:]) != a.match.server {
		return nil
	}
	switch k[8] {
	case cache:
		if len(v) != 24 {
			return errCorrupt
		}
		c := a.cache[string(k[9:])]
		if c.Name == "" {
			c.Name = string(k[9:])
		}
		c.Queries += n
		c.Hits += be.Uint64(v[8:])
		c.LazyHits += be.Uint64(v[16:])
		a.cache[c.Name] = c
	case rejection:
		a.Rejected += n
		point.Rejected += n
	case malformed:
		a.Malformed += n
	case query:
		e, err := readDimensions(k[9:])
		if err != nil || len(v) < 16 || (len(v)-16)%8 != 0 {
			return errCorrupt
		}
		if !e.matches(a.match) {
			return nil
		}
		a.Total += n
		point.Total += n
		if len(e.user) != 0 {
			a.users.add(e.user, n)
		}
		a.types.add(e.qtype, n)
		a.rcodes.add(e.rcode, n)
		a.protocols.add(e.protocol, n)
		failed := string(e.rcode) == "SERVFAIL"
		if err := a.domains.add(e.domain, n, failed); err != nil {
			return err
		}
		if failed {
			a.Failed += n
			point.Failed += n
		}
		local := time.Unix(t, 0)
		a.heat[local.Weekday()][local.Hour()] += n
		a.elapsed += float64(be.Uint64(v[8:]))
		for j := 16; j < len(v); j += 8 {
			a.latency[be.Uint32(v[j:])] += uint64(be.Uint32(v[j+4:]))
		}
	default:
		return errCorrupt
	}
	return nil
}

func (a *aggregate) finish() Summary {
	a.Active = len(a.users)
	a.Users = a.users.rank(a.Active)
	a.Types = a.types.rank(topLimit)
	a.RCodes = a.rcodes.rank(topLimit)
	a.Protocols = a.protocols.rank(topLimit)
	a.Caches = make([]Cache, 0, len(a.cache))
	for _, c := range a.cache {
		a.Caches = append(a.Caches, c)
	}
	slices.SortFunc(a.Caches, func(a, b Cache) int { return strings.Compare(a.Name, b.Name) })
	a.Heatmap = make([]Heat, 0, 168)
	for d, day := range a.heat {
		for h, n := range day {
			a.Heatmap = append(a.Heatmap, Heat{d, h, n})
		}
	}
	if a.Total > 0 {
		a.AvgMs = a.elapsed / float64(a.Total) / float64(time.Millisecond)
		bins := make([]uint32, 0, len(a.latency))
		for bin := range a.latency {
			bins = append(bins, bin)
		}
		slices.Sort(bins)
		var seen uint64
		for _, bin := range bins {
			seen += a.latency[bin]
			if seen >= a.Total-a.Total/20 {
				a.P95Ms = float64(bin) / 1000
				break
			}
		}
	}
	return a.Summary
}

// Summary reports whole minutes overlapping [from,to) across all servers.
func (s *Store) Summary(from, to time.Time, userID, domain string) (Summary, error) {
	return s.SummaryContext(context.Background(), from, to, userID, domain)
}

func (s *Store) SummaryContext(ctx context.Context, from, to time.Time, userID, domain string) (Summary, error) {
	return s.SummaryFor(ctx, from, to, Scope{UserID: userID, Domain: domain})
}

// SummaryFor keeps plugin counters global. Live QPS and anonymous counters
// follow the server selection, independently of user and domain filters.
func (s *Store) SummaryFor(ctx context.Context, from, to time.Time, scope Scope) (Summary, error) {
	return s.summaryFor(ctx, from, to, scope, false)
}

// UserCounts skips upstream and domain rankings during the periodic refresh
// of the user management page. It uses the same time boundaries as SummaryFor.
func (s *Store) UserCounts(ctx context.Context, from, to time.Time, scope Scope) (Summary, error) {
	return s.summaryFor(ctx, from, to, scope, true)
}

// StorageStatus is a snapshot, independent of the selected DNS time range.
func (s *Store) StorageStatus() Storage { return s.storage() }

func (s *Store) summaryFor(ctx context.Context, from, to time.Time, scope Scope, usersOnly bool) (Summary, error) {
	if err := s.commandContext(ctx, request{}); err != nil {
		return Summary{}, err
	}
	s.policy.RLock()
	defer s.policy.RUnlock()
	if s.closed {
		return Summary{}, os.ErrClosed
	}
	logCutoff, cutoff := s.cutoffs()
	to = s.endTime(to)
	var upstreams []UpstreamRow
	if !usersOnly {
		var err error
		upstreams, err = s.rankUpstreams(ctx, from, to, logCutoff, scope.filter())
		if err != nil {
			if ctx.Err() == nil {
				s.problem("上游统计读取失败，请检查存储目录", 0)
			}
			return Summary{}, err
		}
	}
	if from.Before(cutoff) {
		from = cutoff
	}
	empty := !from.Before(to)
	from = from.Truncate(time.Minute)
	to = to.Add(time.Minute - time.Nanosecond).Truncate(time.Minute)
	a := aggregate{
		match: scope.filter(), from: from.Unix(), step: stepSeconds(int64(to.Sub(from) / time.Second)),
		users: counts{}, types: counts{}, rcodes: counts{}, protocols: counts{},
		domains: domainRanker{dir: s.dir, ctx: ctx, seed: maphash.MakeSeed()},
		cache:   map[string]Cache{}, latency: map[uint32]uint64{},
	}
	defer func() {
		if err := a.domains.close(); err != nil {
			s.problem("清理域名排行临时文件失败，请检查存储目录", 0)
		}
	}()
	a.Upstreams = upstreams
	a.Storage = s.storage()
	a.LiveQPS = s.live.qps(s.now().Unix(), scope.ServerID)
	a.Trend = []Point{}
	if empty {
		a.Domains, a.Failures = []Count{}, []Count{}
		return a.finish(), nil
	}
	for t := a.from; t < to.Unix(); t += a.step {
		a.Trend = append(a.Trend, Point{Time: t})
	}
	lo, hi := stamp(from), stamp(to)
	for _, p := range s.stats.periods(from, to) {
		if err := ctx.Err(); err != nil {
			return Summary{}, err
		}
		err := s.stats.visit(p, func(b *bolt.Bucket) error {
			c := b.Cursor()
			for k, v := c.Seek(lo); k != nil && bytes.Compare(k, hi) < 0; k, v = c.Next() {
				if err := ctx.Err(); err != nil {
					return err
				}
				if usersOnly {
					if len(k) < 9 || len(v) < 8 {
						return errCorrupt
					}
					if k[8] == query {
						e, err := readDimensions(k[9:])
						if err != nil {
							return err
						}
						if len(e.user) > 0 && e.matches(a.match) {
							a.users.add(e.user, be.Uint64(v))
						}
					}
					continue
				}
				if err := a.collect(k, v); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return Summary{}, ctx.Err()
			}
			s.problem("统计读取失败，请检查存储目录", 0)
			return Summary{}, err
		}
	}
	if usersOnly {
		return Summary{Users: a.users.rank(len(a.users)), Storage: a.Storage}, nil
	}
	if err := a.domains.finish(&a.Summary); err != nil {
		if ctx.Err() == nil {
			s.problem("域名排行汇总失败，请检查存储空间", 0)
		}
		return Summary{}, err
	}
	return a.finish(), nil
}
