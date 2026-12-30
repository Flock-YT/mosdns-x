package fastforward

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	"golang.org/x/net/publicsuffix"
	"hash/fnv"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"
)

type smartClass struct{ group, exact string }

func classifySmartQuery(qCtx *query_context.Context) smartClass {
	q := qCtx.Q()
	if len(q.Question) == 0 {
		return smartClass{group: "unknown", exact: "unknown"}
	}
	question := q.Question[0]
	domain := strings.ToLower(strings.TrimSuffix(question.Name, "."))
	root, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		root = domain
	}
	tag := qCtx.GetRequestTag()
	if len(tag) > 96 {
		h := fnv.New64a()
		_, _ = h.Write([]byte(tag))
		tag = "hash:" + strconv.FormatUint(h.Sum64(), 16)
	}
	flag := byte('0')
	if q.IsEdns0() != nil {
		flag++
	}
	if q.CheckingDisabled {
		flag += 2
	}
	prefix := tag + "\x00" + strconv.Itoa(int(question.Qtype)) + "\x00" + strconv.Itoa(int(question.Qclass)) + "\x00" + string(flag) + "\x00"
	class := smartClass{group: "g\x00" + prefix + root}
	if domain != root {
		class.exact = "e\x00" + prefix + domain
	}
	return class
}

type smartStat struct {
	good, bad, latencyMS, slowMS float64
	updated                      time.Time
}

func (st *smartStat) counts(now time.Time) (float64, float64) {
	if st.updated.IsZero() {
		return 0, 0
	}
	factor := math.Exp2(-max(0, now.Sub(st.updated).Seconds()) / 600)
	return st.good * factor, st.bad * factor
}
func (st *smartStat) update(now time.Time, outcome int, latency time.Duration, weight float64) {
	st.good, st.bad = st.counts(now)
	st.updated = now
	if outcome == 1 {
		st.good += weight
		ms := max(1.0, float64(latency)/float64(time.Millisecond))
		if st.latencyMS == 0 {
			st.latencyMS = ms
			st.slowMS = ms
			return
		}
		st.latencyMS += (ms - st.latencyMS) * 0.2 * weight
		step := 0.05
		if ms > st.slowMS {
			step = 0.3
		}
		st.slowMS += (ms - st.slowMS) * step * weight
	} else if outcome == 2 || outcome == 3 {
		st.bad += weight
	}
}
func blendSmartStat(st *smartStat, priorP, priorMS float64, now time.Time, priorWeight float64) (float64, float64) {
	if st == nil {
		return priorP, priorMS
	}
	good, bad := st.counts(now)
	p := (priorP*priorWeight + good) / (priorWeight + good + bad)
	ms := priorMS
	if good > 0 && st.latencyMS > 0 {
		w := min(good, 20)
		ms = (4*priorMS + w*(0.4*st.latencyMS+0.6*st.slowMS)) / (4 + w)
	}
	return p, ms
}

type smartBucket struct {
	key   string
	stats []smartStat
	link  *list.Element
}
type smartHealth struct {
	failures, opens int
	coolUntil       time.Time
	probing         bool
}
type smartSelector struct {
	mu       sync.Mutex
	global   []smartStat
	buckets  map[string]*smartBucket
	lru      list.List
	inFlight []int
	health   []smartHealth
}

func newSmartSelector(n int) *smartSelector {
	return &smartSelector{global: make([]smartStat, n), buckets: make(map[string]*smartBucket), inFlight: make([]int, n), health: make([]smartHealth, n)}
}
func (s *smartSelector) bucket(key string, create bool) *smartBucket {
	if key == "" {
		return nil
	}
	if b := s.buckets[key]; b != nil {
		s.lru.MoveToFront(b.link)
		return b
	}
	if !create {
		return nil
	}
	b := &smartBucket{key: key, stats: make([]smartStat, len(s.global))}
	b.link = s.lru.PushFront(b)
	s.buckets[key] = b
	if s.lru.Len() > 4096 {
		old := s.lru.Remove(s.lru.Back()).(*smartBucket)
		delete(s.buckets, old.key)
	}
	return b
}
func (s *smartSelector) selectOne(class smartClass) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	group, exact := s.bucket(class.group, false), s.bucket(class.exact, false)
	weights := make([]float64, len(s.global))
	total := 0.0
	eligible := 0
	for i := range weights {
		h := &s.health[i]
		if now.Before(h.coolUntil) || h.probing {
			continue
		}
		p, ms := blendSmartStat(&s.global[i], .85, 200, now, 6)
		if group != nil {
			p, ms = blendSmartStat(&group.stats[i], p, ms, now, 8)
		}
		if exact != nil {
			p, ms = blendSmartStat(&exact.stats[i], p, ms, now, 8)
		}
		weights[i] = math.Pow(p, 3) / (50 + ms) / (1 + .25*float64(s.inFlight[i]))
		total += weights[i]
		eligible++
	}
	if eligible == 0 {
		eligible = len(weights)
		for i := range weights {
			weights[i] = 1 / (1 + float64(s.inFlight[i]))
			total += weights[i]
		}
	}
	draw := rand.Float64()
	chosen := 0
	for i, w := range weights {
		if w <= 0 {
			continue
		}
		chosen = i
		draw -= .1/float64(eligible) + .9*w/total
		if draw < 0 {
			break
		}
	}
	s.inFlight[chosen]++
	if !s.health[chosen].coolUntil.IsZero() {
		s.health[chosen].probing = true
	}
	return chosen
}
func (s *smartSelector) observe(i int, class smartClass, outcome int, latency time.Duration, replay bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inFlight[i]--
	h := &s.health[i]
	h.probing = false
	if outcome == 0 {
		return
	}
	now := time.Now()
	if outcome == 1 || outcome == 2 {
		*h = smartHealth{}
	} else if outcome == 3 {
		h.failures++
		if h.failures >= 3 {
			h.failures = 0
			h.coolUntil = now.Add(time.Duration(5<<min(h.opens, 4)) * time.Second)
			h.opens++
		}
	}
	weight := 1.0
	if replay {
		weight = .25
	}
	s.global[i].update(now, outcome, latency, weight)
	for _, key := range []string{class.group, class.exact} {
		if b := s.bucket(key, true); b != nil {
			b.stats[i].update(now, outcome, latency, weight)
		}
	}
}
func (f *fastForward) exchangeSmart(ctx context.Context, q *query_context.Context) (*dns.Msg, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	class := classifySmartQuery(q)
	i := f.smart.selectOne(class)
	if q.Trace != nil {
		traceForward(q, f.logAddresses[i:i+1])
	}
	started := time.Now()
	deadline, hasDeadline := ctx.Deadline()
	short := hasDeadline && time.Until(deadline) < 250*time.Millisecond
	send := *q.Q()
	u := f.upstreamWrappers[i]
	r, err := attempt.Exchange(ctx, q.ReqMeta().ObserveUpstream, u.Address(), u.Exchange, &send)
	outcome := 1
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		outcome = 0
	case err != nil:
		outcome = 3
		if short && errors.Is(err, context.DeadlineExceeded) {
			outcome = 0
		}
	case r == nil:
		outcome = 3
	case r.Rcode != dns.RcodeSuccess && r.Rcode != dns.RcodeNameError:
		outcome = 2
		name := dns.RcodeToString[r.Rcode]
		if name == "" {
			name = strconv.Itoa(r.Rcode)
		}
		err = fmt.Errorf("fast_forward smart upstream #%d returned DNS %s", i, name)
	}
	f.smart.observe(i, class, outcome, time.Since(started), q.IsReplay())
	if err != nil {
		return nil, err
	}
	return r, nil
}
