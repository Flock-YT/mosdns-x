// Package dnsstats records external DNS queries and anonymous
// rejection counters. Only query logs include client IPs, ECS and answer records.
package dnsstats

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Event struct {
	Time                                            time.Time
	ServerID, UserID, Domain, Type, Protocol, RCode string
	Latency                                         time.Duration
	Rejected, Malformed                             bool
	SummaryOnly                                     bool // Logging was disabled when this query started.
	Details                                         *LogDetails
}

// Cache contains the increments from one cache instance over a sample period.
// LazyHits is a subset of Hits.
type Cache struct {
	Name     string `json:"name"`
	Queries  uint64 `json:"queries"`
	Hits     uint64 `json:"hits"`
	LazyHits uint64 `json:"lazyHits"`
}

type Settings struct {
	LogDays    int  `json:"logDays"`
	StatsDays  int  `json:"statsDays"`
	LogEnabled bool `json:"logEnabled"`
}

type Storage struct {
	Bytes     int64  `json:"bytes"`
	FreeBytes int64  `json:"freeBytes"`
	Dropped   uint64 `json:"dropped"`
	LastError string `json:"lastError"`
	LastDrop  int64  `json:"lastDrop"`
}

func (o Settings) valid() bool {
	return o.LogDays >= 1 && o.LogDays <= 365 && o.StatsDays >= 1 && o.StatsDays <= 3650
}

const (
	queueSize = 8192
	batchSize = 512
)

type record struct {
	Event
	cache    Cache
	upstream upstreamEvent
}

// Sending a command through the same queue as incoming events provides an
// ordering point for reads, retention changes, clearing and graceful shutdown.
type request struct {
	record
	clear    string
	settings *Settings
	persist  func() error
	result   chan error
}

type Store struct {
	dir         string
	logs, stats *archive
	upstreams   *archive
	inbox       chan request
	sendMu      sync.RWMutex // protects closing inbox, never held by a disk operation
	stopped     bool
	done        chan struct{}
	closeErr    error
	policy      sync.RWMutex // protects settings and excludes deletion while querying
	opts        Settings
	logEnabled  atomic.Bool // fast path for collecting per-request details
	closed      bool
	healthMu    sync.Mutex
	health      Storage
	cacheMu     sync.Mutex
	caches      []cacheSource
	live        rateWindow
	now         func() time.Time
}

func Open(dir string, opts Settings) (*Store, error) {
	return open(dir, opts, time.Now)
}

func open(dir string, opts Settings, now func() time.Time) (*Store, error) {
	if opts == (Settings{}) {
		opts = Settings{LogDays: 7, StatsDays: 30, LogEnabled: true}
	}
	if !opts.valid() || dir == "" {
		return nil, errors.New("invalid DNS statistics configuration")
	}
	s := &Store{dir: dir, opts: opts, now: now, inbox: make(chan request, queueSize), done: make(chan struct{})}
	var err error
	s.logs, err = loadArchive(filepath.Join(dir, "logs"), time.Hour)
	if err != nil {
		return nil, err
	}
	s.stats, err = loadArchive(filepath.Join(dir, "stats"), 24*time.Hour)
	if err != nil {
		return nil, err
	}
	s.upstreams, err = loadArchive(filepath.Join(dir, "upstreams"), time.Hour)
	if err != nil {
		return nil, err
	}
	s.logEnabled.Store(opts.LogEnabled)
	s.cleanup()
	go s.run()
	return s, nil
}

func (s *Store) LogEnabled() bool { return s.logEnabled.Load() }

// Record returns without waiting for storage even under sustained overload.
func (s *Store) Record(e Event) {
	now := s.now()
	if e.Time.IsZero() {
		e.Time = now
	}
	// Never persist any part of an invalid credential, even if supplied in
	// another field. Malformed packets have only an anonymous counter.
	switch {
	case e.Rejected:
		e = Event{Time: e.Time, ServerID: e.ServerID, Rejected: true}
	case e.Malformed:
		e = Event{Time: e.Time, ServerID: e.ServerID, Malformed: true}
	default:
		// Count before enqueue so storage pressure cannot suppress live QPS.
		s.live.add(e.Time.Unix(), now.Unix(), e.ServerID)
	}
	s.enqueue(record{Event: e})
}

func (s *Store) RecordCache(at time.Time, c Cache) {
	if at.IsZero() {
		at = s.now()
	}
	if c.Name == "" {
		return
	}
	s.enqueue(record{Event: Event{Time: at}, cache: c})
}

func (s *Store) enqueue(rec record) {
	s.sendMu.RLock()
	defer s.sendMu.RUnlock()
	if s.stopped {
		return
	}
	select {
	case s.inbox <- request{record: rec}:
	default:
		s.problem("统计队列已满，部分数据未记录", 1)
	}
}

func (s *Store) problem(reason string, dropped int) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	s.health.LastError = reason
	if dropped > 0 {
		s.health.Dropped += uint64(dropped)
		s.health.LastDrop = s.now().Unix()
	}
}

func (s *Store) storage() Storage {
	s.healthMu.Lock()
	status := s.health
	s.healthMu.Unlock()
	status.FreeBytes = freeBytes(s.dir)
	status.Bytes = s.logs.bytes.Load() + s.stats.bytes.Load() + s.upstreams.bytes.Load()
	return status
}

func (s *Store) command(req request) error {
	return s.commandContext(context.Background(), req)
}

func (s *Store) commandContext(ctx context.Context, req request) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	req.result = make(chan error, 1)
	s.sendMu.RLock()
	if s.stopped {
		s.sendMu.RUnlock()
		return os.ErrClosed
	}
	select {
	case s.inbox <- req:
	case <-ctx.Done():
		s.sendMu.RUnlock()
		return ctx.Err()
	}
	s.sendMu.RUnlock()
	select {
	case err := <-req.result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) endTime(to time.Time) time.Time {
	if to.IsZero() {
		return s.now().Add(time.Nanosecond)
	}
	// Clamp before encoding the nanosecond index so far-future bounds cannot wrap.
	if last := time.Unix(0, math.MaxInt64).Truncate(time.Minute); to.After(last) {
		return last
	}
	return to
}

// SetSettings is for callers without a persistent settings store.
func (s *Store) SetSettings(opts Settings) {
	_ = s.UpdateSettings(opts, nil)
}

// UpdateSettings orders the policy change with pending writes. The callback
// must atomically persist the new policy and must not call back into Store.
// If it fails, the previous policy remains in force.
func (s *Store) UpdateSettings(opts Settings, persist func() error) error {
	if !opts.valid() {
		return errors.New("invalid DNS statistics settings")
	}
	return s.command(request{settings: &opts, persist: persist})
}

func (s *Store) Clear(target string) error {
	if target != "logs" && target != "stats" && target != "all" {
		return errors.New("invalid DNS statistics clear target")
	}
	if target != "logs" {
		// Don't allow a sample taken before this clear to enter the queue
		// after it. Discard pending deltas without writing them to disk.
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		s.sampleCachesLocked(false)
	}
	return s.command(request{clear: target})
}

func (s *Store) Close() error {
	s.sendMu.Lock()
	if !s.stopped {
		s.stopped = true
		close(s.inbox)
	}
	s.sendMu.Unlock()
	<-s.done
	return s.closeErr
}

func (s *Store) run() {
	defer close(s.done)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	maintenance := time.NewTicker(5 * time.Minute)
	defer maintenance.Stop()
	batch := make([]record, 0, batchSize)
	flush := func() {
		if len(batch) > 0 {
			s.commit(batch)
			clear(batch)
			batch = batch[:0]
		}
	}
	for {
		select {
		case req, ok := <-s.inbox:
			if !ok {
				flush()
				s.policy.Lock()
				s.closed = true
				s.closeErr = errors.Join(s.logs.close(), s.stats.close(), s.upstreams.close())
				s.policy.Unlock()
				return
			}
			if req.result != nil {
				flush()
				req.result <- s.apply(req)
				continue
			}
			batch = append(batch, req.record)
			if len(batch) == batchSize {
				flush()
			}
		case <-tick.C:
			flush()
		case <-maintenance.C:
			s.policy.Lock()
			s.cleanup()
			s.policy.Unlock()
		}
	}
}

func (s *Store) apply(req request) error {
	if req.settings == nil && req.clear == "" {
		return nil
	}
	s.policy.Lock()
	defer s.policy.Unlock()
	if req.settings != nil {
		// Visibility advances continuously, but background deletion runs only
		// every five minutes. Remove everything already expired in any window
		// being widened BEFORE saving it. Otherwise stale rows would reappear,
		// also after a restart. No shortening is applied until persistence succeeds.
		widenLogs := req.settings.LogDays > s.opts.LogDays
		widenStats := req.settings.StatsDays > s.opts.StatsDays
		if widenLogs || widenStats {
			if err := s.purgeExpired(widenLogs, widenStats); err != nil {
				return err
			}
		}
		if req.persist != nil {
			if err := req.persist(); err != nil {
				return err
			}
		}
		s.opts = *req.settings
		s.logEnabled.Store(s.opts.LogEnabled)
		// Once committed, the new cutoffs restrict reads even if physical
		// deletion fails. Maintenance will retry and widening must pass the
		// check above. Pausing logging does not change existing log retention.
		_ = s.purgeExpired(!widenLogs, !widenStats)
		return nil
	}
	var err error
	if req.clear == "logs" || req.clear == "all" {
		err = errors.Join(s.logs.purge(time.Time{}), s.upstreams.purge(time.Time{}))
	}
	if req.clear == "stats" || req.clear == "all" {
		err = errors.Join(err, s.stats.purge(time.Time{}))
	}
	if err != nil {
		s.problem("清空统计数据失败，请检查存储目录", 0)
	}
	return err
}

func (s *Store) cutoffs() (time.Time, time.Time) {
	now := s.now()
	return now.Add(-time.Duration(s.opts.LogDays) * 24 * time.Hour), now.Add(-time.Duration(s.opts.StatsDays) * 24 * time.Hour).Truncate(time.Minute)
}

func (s *Store) cleanup() {
	_ = s.purgeExpired(true, true)
}

func (s *Store) purgeExpired(logs, stats bool) error {
	lc, sc := s.cutoffs()
	var err error
	if logs {
		err = errors.Join(s.logs.purge(lc), s.upstreams.purge(lc))
	}
	if stats {
		err = errors.Join(err, s.stats.purge(sc))
	}
	if err != nil {
		s.problem("清理过期数据失败，稍后将自动重试", 0)
	}
	return err
}

func (s *Store) commit(batch []record) {
	lc, sc := s.cutoffs()
	logs := make(map[int64][]record)
	upstreams := make(map[int64][]record)
	stats := make(map[int64][]record)
	for i := range batch {
		e := &batch[i]
		e.Domain = canonical(e.Domain)
		if e.upstream.address != "" {
			if s.opts.LogEnabled && !e.Time.Before(lc) {
				hour := s.upstreams.period(e.Time)
				upstreams[hour] = append(upstreams[hour], *e)
			}
			continue
		}
		e.Type = strings.ToUpper(e.Type)
		e.RCode = strings.ToUpper(e.RCode)
		e.Latency = max(e.Latency, 0)
		if s.opts.LogEnabled && !e.SummaryOnly && !e.Rejected && !e.Malformed && e.cache.Name == "" && !e.Time.Before(lc) {
			hour := s.logs.period(e.Time)
			logs[hour] = append(logs[hour], *e)
		}
		if !e.Time.Before(sc) {
			day := s.stats.period(e.Time)
			stats[day] = append(stats[day], *e)
		}
	}
	for day, events := range stats {
		if err := s.stats.write(day, events, writeStats); err != nil {
			s.problem("统计写入失败，请检查磁盘空间和目录权限", len(events))
		}
	}
	for hour, events := range upstreams {
		if err := s.upstreams.write(hour, events, writeUpstreams); err != nil {
			s.problem("上游统计写入失败，请检查磁盘空间和目录权限", len(events))
		}
	}
	for hour, events := range logs {
		if err := s.logs.write(hour, events, writeLogs); err != nil {
			s.problem("查询明细写入失败，请检查磁盘空间和目录权限", len(events))
		}
	}
}

func canonical(domain string) string {
	if domain == "." {
		return "."
	}
	return strings.TrimSuffix(strings.ToLower(domain), ".")
}

// Scope selects a subset of external queries. Empty fields match all values.
type Scope struct {
	ServerID, UserID, Domain string
}

type filter struct {
	server, user, domain string
	exact                bool
}

func (s Scope) filter() filter {
	domain, exact := strings.CutPrefix(s.Domain, "=")
	return filter{s.ServerID, s.UserID, canonical(domain), exact}
}
