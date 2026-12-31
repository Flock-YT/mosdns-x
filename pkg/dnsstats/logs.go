package dnsstats

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type Answer struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	TTL   uint32 `json:"ttl"`
}

type LogDetails struct {
	ClientIP    string   `json:"clientIp,omitempty"`
	IncomingECS string   `json:"incomingEcs,omitempty"`
	UpstreamECS string   `json:"upstreamEcs,omitempty"`
	Upstreams   []string `json:"upstreams,omitempty"`
	Forwarded   bool     `json:"forwarded,omitempty"`
	CacheHit    bool     `json:"cacheHit"`
	Answers     []Answer `json:"answers,omitempty"`
}

type LogItem struct {
	ServerID  string      `json:"serverId"`
	Details   *LogDetails `json:"details,omitempty"`
	Time      int64       `json:"time"`
	UserID    string      `json:"userId"`
	Domain    string      `json:"domain"`
	Type      string      `json:"type"`
	RCode     string      `json:"rcode"`
	Protocol  string      `json:"protocol"`
	LatencyMs float64     `json:"latencyMs"`
}

type LogPage struct {
	Items      []LogItem `json:"items"`
	NextCursor string    `json:"nextCursor"`
	Storage    Storage   `json:"storage"`
}

var ErrInvalidCursor = errors.New("invalid DNS log cursor")

// A log key is (timestamp, segment number, sequence). A per-segment sequence
// keeps records unique even for simultaneous queries or a clock adjustment.
const logKeySize = 8 + 4 + 8

// Latencies are non-negative int64s. Use the unused high bit to mark a
// length-prefixed details block before the original dimensions. This keeps
// older rows readable and lets filtering skip JSON decoding entirely.
const hasDetails uint64 = 1 << 63

func writeLogs(b *bolt.Bucket, number uint32, events []record) error {
	if err := indexClientIPs(b, events); err != nil {
		return err
	}
	idx, err := prepareLogIndex(b)
	if err != nil {
		return err
	}
	b.FillPercent = .9
	for _, r := range events {
		id, err := b.NextSequence()
		if err != nil {
			return err
		}
		k := binary.BigEndian.AppendUint32(stamp(r.Time), number)
		k = binary.BigEndian.AppendUint64(k, id)
		v := binary.BigEndian.AppendUint64(nil, uint64(r.Latency))
		if r.Details != nil {
			data, err := json.Marshal(r.Details)
			if err != nil {
				return err
			}
			binary.BigEndian.PutUint64(v, uint64(r.Latency)|hasDetails)
			v = binary.BigEndian.AppendUint32(v, uint32(len(data)))
			v = append(v, data...)
		}
		v = append(v, dimensions(r.Event)...)
		if err := b.Put(k, v); err != nil {
			return err
		}
		if idx != nil {
			if err := addLogIndex(idx, k, r.Event); err != nil {
				return err
			}
		}
	}
	if idx != nil {
		return idx.SetSequence(b.Sequence())
	}
	return nil
}

// The domain occupies the final field, so even a binary DNS label cannot
// alter the interpretation of a trusted field. The other fields are internal
// identifiers or names produced by the resolver.
func dimensions(e Event) string {
	return e.ServerID + "\x00" + e.UserID + "\x00" + e.Type + "\x00" + e.RCode + "\x00" + e.Protocol + "\x00" + e.Domain
}

type fields struct{ server, user, qtype, rcode, protocol, domain []byte }

// All slices borrow storage from the current transaction.
func readDimensions(row []byte) (fields, error) {
	var e fields
	for _, dst := range []*[]byte{&e.server, &e.user, &e.qtype, &e.rcode, &e.protocol} {
		var ok bool
		*dst, row, ok = bytes.Cut(row, []byte{0})
		if !ok {
			return e, errCorrupt
		}
	}
	e.domain = row
	return e, nil
}

func (e fields) matches(f filter) bool {
	return (f.server == "" || f.server == string(e.server)) &&
		(f.user == "" || f.user == string(e.user)) &&
		(f.domain == "" || f.domain == string(e.domain) || !f.exact && bytes.Contains(e.domain, []byte(f.domain)))
}

type logEntry struct {
	key  [logKeySize]byte
	item LogItem
}

// Borrow the dimensions and raw detail block only for the current transaction.
func splitLog(v []byte) (latency uint64, details, row []byte, err error) {
	if len(v) < 8 {
		return 0, nil, nil, errCorrupt
	}
	latency, row = binary.BigEndian.Uint64(v), v[8:]
	if latency&hasDetails != 0 {
		if len(row) < 4 {
			return 0, nil, nil, errCorrupt
		}
		size := binary.BigEndian.Uint32(row)
		row = row[4:]
		if uint64(size) > uint64(len(row)) {
			return 0, nil, nil, errCorrupt
		}
		details, row = row[:size], row[size:]
		latency &^= hasDetails
	}
	return
}

// Logs returns newest first. The cursor is an exclusive upper bound, so
// concurrent inserts do not shift subsequent pages as they would with offsets.
func (s *Store) Logs(from, to time.Time, userID, domain, qtype, rcode, cursor string, limit int) (LogPage, error) {
	return s.LogsContext(context.Background(), from, to, userID, domain, qtype, rcode, cursor, limit)
}

func (s *Store) LogsContext(ctx context.Context, from, to time.Time, userID, domain, qtype, rcode, cursor string, limit int) (LogPage, error) {
	return s.LogsFor(ctx, from, to, Scope{UserID: userID, Domain: domain}, qtype, rcode, cursor, limit)
}

// LogsFor applies all filters before selecting a page of log entries.
func (s *Store) LogsFor(ctx context.Context, from, to time.Time, scope Scope, qtype, rcode, cursor string, limit int) (LogPage, error) {
	page := LogPage{Items: []LogItem{}}
	if limit <= 0 {
		limit = 50
	}
	limit = min(200, limit)
	var after []byte
	if cursor != "" {
		if len(cursor) != base64.RawURLEncoding.EncodedLen(logKeySize) {
			return page, ErrInvalidCursor
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
		if err != nil || len(raw) != logKeySize {
			return page, ErrInvalidCursor
		}
		after = raw
	}
	if err := s.commandContext(ctx, request{}); err != nil {
		return page, err
	}
	s.policy.RLock()
	defer s.policy.RUnlock()
	if s.closed {
		return page, os.ErrClosed
	}
	// Include failures from the flushed batch even when there are no rows.
	page.Storage = s.storage()
	cutoff, _ := s.cutoffs()
	if from.Before(cutoff) {
		from = cutoff
	}
	to = s.endTime(to)
	if !from.Before(to) {
		return page, nil
	}
	qtype, rcode = strings.ToUpper(qtype), strings.ToUpper(rcode)
	f := scope.filter()
	prefix := f.logPrefix()
	lo, hi := stamp(from), stamp(to)
	if after != nil && bytes.Compare(after, hi) < 0 {
		hi = after
	}
	if bytes.Compare(lo, hi) >= 0 {
		return page, nil
	}
	periods := s.logs.periods(from, time.Unix(0, int64(binary.BigEndian.Uint64(hi))).Add(time.Nanosecond))
	slices.Reverse(periods)
	var entries []logEntry
	for _, p := range periods {
		if err := ctx.Err(); err != nil {
			return page, err
		}
		// Multiple size-rotated segments in one hour can overlap in time
		// when a slow query finishes after a more recent one.
		base := len(entries)
		err := s.logs.visit(p, func(b *bolt.Bucket) error {
			c := newLogCursor(b, prefix, lo, hi)
			n := 0
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				k, v, err := c.prev()
				if err != nil {
					return err
				}
				if k == nil {
					break
				}
				// A rollback may have removed expired primary rows without
				// knowing about their secondary keys.
				if v == nil && len(c.prefix) > 0 {
					continue
				}
				latency, details, row, err := splitLog(v)
				if err != nil {
					return err
				}
				e, err := readDimensions(row)
				if err != nil {
					return err
				}
				if !e.matches(f) || qtype != "" && string(e.qtype) != qtype || rcode != "" && string(e.rcode) != rcode {
					continue
				}
				item := LogItem{
					Time:     int64(binary.BigEndian.Uint64(k)) / int64(time.Second),
					ServerID: string(e.server), UserID: string(e.user), Domain: string(e.domain), Type: string(e.qtype),
					RCode: string(e.rcode), Protocol: string(e.protocol),
					LatencyMs: float64(latency) / float64(time.Millisecond),
				}
				if details != nil {
					item.Details = new(LogDetails)
					if err := json.Unmarshal(details, item.Details); err != nil {
						return errCorrupt
					}
				}
				entries = append(entries, logEntry{[logKeySize]byte(k), item})
				n++
				if n >= limit+1-base {
					break
				}
			}
			slices.SortFunc(entries[base:], func(a, b logEntry) int { return bytes.Compare(b.key[:], a.key[:]) })
			if len(entries) > limit+1 {
				entries = entries[:limit+1]
			}
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return page, ctx.Err()
			}
			s.problem("查询明细读取失败，请检查存储目录", 0)
			return page, err
		}
		if len(entries) > limit {
			break
		}
	}
	if len(entries) > limit {
		page.NextCursor = base64.RawURLEncoding.EncodeToString(entries[limit-1].key[:])
		entries = entries[:limit]
	}
	for _, entry := range entries {
		page.Items = append(page.Items, entry.item)
	}
	return page, nil
}
