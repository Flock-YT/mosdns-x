package dnsstats

import (
	"bytes"
	"context"
	"slices"
	"time"

	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	bolt "go.etcd.io/bbolt"
)

// Count also includes canceled attempts. Only successful exchanges contribute
// latency. A zero denominator is displayed as unavailable by the console.
type UpstreamRow struct {
	Name    string  `json:"name"`
	Count   uint64  `json:"count"`
	Success uint64  `json:"success"`
	Failed  uint64  `json:"failed"`
	AvgMs   float64 `json:"avgMs"`
}

type upstreamEvent struct {
	address string
	result  attempt.Outcome
}

// RecordUpstream never increments client counters or adds a query log entry.
// The caller supplies the same sanitized display address as the query trace.
func (s *Store) RecordUpstream(start time.Time, scope Scope, address string, elapsed time.Duration, result attempt.Outcome) {
	if !s.LogEnabled() || address == "" {
		return
	}
	s.enqueue(record{
		Event:    Event{Time: start, ServerID: scope.ServerID, UserID: scope.UserID, Domain: scope.Domain, Latency: max(elapsed, 0)},
		upstream: upstreamEvent{address, result},
	})
}

// Keep an exact time index for arbitrary windows, retention and domain
// filtering. Whole segments use compact per-server/user/address counters.
var upstreamTotals = []byte("upstream-totals-v1")

type upstreamCounts struct {
	total, success, failed, nanos uint64
}

func (c *upstreamCounts) add(result attempt.Outcome, elapsed uint64) {
	c.total++
	switch result {
	case attempt.Success:
		c.success++
		c.nanos += elapsed
	case attempt.Failure:
		c.failed++
	}
}

func (c *upstreamCounts) merge(v []byte) error {
	if len(v) != 32 {
		return errCorrupt
	}
	c.total += be.Uint64(v)
	c.success += be.Uint64(v[8:])
	c.failed += be.Uint64(v[16:])
	c.nanos += be.Uint64(v[24:])
	return nil
}

func writeUpstreams(b *bolt.Bucket, _ uint32, events []record) error {
	b.FillPercent = .9
	index := b.Tx().Bucket(upstreamTotals)
	if b.Sequence() == 0 && index == nil {
		var err error
		index, err = b.Tx().CreateBucket(upstreamTotals)
		if err != nil {
			return err
		}
	}
	batch := make(map[string]*upstreamCounts)
	for _, e := range events {
		id, err := b.NextSequence()
		if err != nil {
			return err
		}
		key := be.AppendUint64(stamp(e.Time), id)
		// The untrusted domain always occupies the last field.
		group := e.ServerID + "\x00" + e.UserID + "\x00" + e.upstream.address
		value := be.AppendUint64([]byte{byte(e.upstream.result)}, uint64(e.Latency))
		value = append(value, group...)
		value = append(value, 0)
		value = append(value, e.Domain...)
		if err := b.Put(key, value); err != nil {
			return err
		}
		if index != nil {
			if batch[group] == nil {
				batch[group] = new(upstreamCounts)
			}
			batch[group].add(e.upstream.result, uint64(e.Latency))
		}
	}
	for group, c := range batch {
		key := []byte(group)
		if old := index.Get(key); old != nil {
			if err := c.merge(old); err != nil {
				return err
			}
		}
		v := be.AppendUint64(nil, c.total)
		v = be.AppendUint64(v, c.success)
		v = be.AppendUint64(v, c.failed)
		v = be.AppendUint64(v, c.nanos)
		if err := index.Put(key, v); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) rankUpstreams(ctx context.Context, from, to, cutoff time.Time, f filter) ([]UpstreamRow, error) {
	if from.Before(cutoff) {
		from = cutoff
	}
	if !from.Before(to) {
		return []UpstreamRow{}, nil
	}
	lo, hi := stamp(from), stamp(to)
	totals := make(map[string]*upstreamCounts)
	for _, p := range s.upstreams.periods(from, to) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := s.upstreams.visit(p, func(b *bolt.Bucket) error {
			cur := b.Cursor()
			first, _ := cur.First()
			if first == nil {
				return nil
			}
			last, _ := cur.Last()
			index := b.Tx().Bucket(upstreamTotals)
			whole := index != nil && f.domain == "" && bytes.Compare(first, lo) >= 0 && bytes.Compare(last, hi) < 0
			var k, v []byte
			if whole {
				cur = index.Cursor()
				k, v = cur.First()
			} else {
				k, v = cur.Seek(lo)
			}
			for ; k != nil && (whole || bytes.Compare(k, hi) < 0); k, v = cur.Next() {
				if err := ctx.Err(); err != nil {
					return err
				}
				group := k
				var d fields
				if !whole {
					if len(v) < 9 || attempt.Outcome(v[0]) > attempt.Canceled {
						return errCorrupt
					}
					group = v[9:]
				}
				var ok bool
				d.server, group, ok = bytes.Cut(group, []byte{0})
				if !ok {
					return errCorrupt
				}
				d.user, group, ok = bytes.Cut(group, []byte{0})
				if !ok {
					return errCorrupt
				}
				if !whole {
					group, d.domain, ok = bytes.Cut(group, []byte{0})
					if !ok {
						return errCorrupt
					}
				}
				if !d.matches(f) {
					continue
				}
				c := totals[string(group)]
				if c == nil {
					c = new(upstreamCounts)
					totals[string(group)] = c
				}
				if whole {
					if err := c.merge(v); err != nil {
						return err
					}
				} else {
					c.add(attempt.Outcome(v[0]), be.Uint64(v[1:]))
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	rows := make([]UpstreamRow, 0, len(totals))
	for name, c := range totals {
		row := UpstreamRow{Name: name, Count: c.total, Success: c.success, Failed: c.failed}
		if c.success > 0 {
			row.AvgMs = float64(c.nanos) / float64(c.success) / float64(time.Millisecond)
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b UpstreamRow) int { return compareCounts(Count{a.Name, a.Count}, Count{b.Name, b.Count}) })
	return rows, nil
}
