package dnsstats

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

type LogItem struct {
	Time      int64   `json:"time"`
	ClientID  string  `json:"clientId"`
	Domain    string  `json:"domain"`
	Type      string  `json:"type"`
	RCode     string  `json:"rcode"`
	Protocol  string  `json:"protocol"`
	LatencyMs float64 `json:"latencyMs"`
}

type LogPage struct {
	Items      []LogItem `json:"items"`
	NextCursor string    `json:"nextCursor"`
}

var ErrInvalidCursor = errors.New("invalid DNS log cursor")

// A log key is (timestamp, segment number, sequence). A per-segment sequence
// keeps records unique even for simultaneous queries or a clock adjustment.
const logKeySize = 8 + 4 + 8

func writeLogs(b *bolt.Bucket, number uint32, events []record) error {
	b.FillPercent = .9
	for _, r := range events {
		id, err := b.NextSequence()
		if err != nil {
			return err
		}
		k := binary.BigEndian.AppendUint32(stamp(r.Time), number)
		k = binary.BigEndian.AppendUint64(k, id)
		v := binary.BigEndian.AppendUint64(nil, uint64(r.Latency))
		v = append(v, dimensions(r.Event)...)
		if err := b.Put(k, v); err != nil {
			return err
		}
	}
	return nil
}

// The domain occupies the final field, so even a binary DNS label cannot
// alter the interpretation of a trusted field. The other fields are internal
// identifiers or names produced by the resolver.
func dimensions(e Event) string {
	return e.ClientID + "\x00" + e.Type + "\x00" + e.RCode + "\x00" + e.Protocol + "\x00" + e.Domain
}

func splitDimensions(data []byte) (Event, error) {
	var e Event
	row := string(data)
	for _, dst := range []*string{&e.ClientID, &e.Type, &e.RCode, &e.Protocol} {
		var ok bool
		*dst, row, ok = strings.Cut(row, "\x00")
		if !ok {
			return e, errCorrupt
		}
	}
	e.Domain = row
	return e, nil
}

type logEntry struct {
	key  [logKeySize]byte
	item LogItem
}

// Logs returns newest first. The cursor is an exclusive upper bound, so
// concurrent inserts do not shift subsequent pages as they would with offsets.
func (s *Store) Logs(from, to time.Time, clientID, domain, qtype, rcode, cursor string, limit int) (LogPage, error) {
	return s.LogsContext(context.Background(), from, to, clientID, domain, qtype, rcode, cursor, limit)
}

func (s *Store) LogsContext(ctx context.Context, from, to time.Time, clientID, domain, qtype, rcode, cursor string, limit int) (LogPage, error) {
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
	cutoff, _ := s.cutoffs()
	if from.Before(cutoff) {
		from = cutoff
	}
	to = s.endTime(to)
	if !from.Before(to) {
		return page, nil
	}
	qtype, rcode = strings.ToUpper(qtype), strings.ToUpper(rcode)
	f := newFilter(clientID, domain)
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
			c := b.Cursor()
			k, v := c.Seek(hi)
			if k == nil {
				k, v = c.Last()
			} else {
				k, v = c.Prev()
			}
			n := 0
			for ; k != nil && bytes.Compare(k, lo) >= 0; k, v = c.Prev() {
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(k) != logKeySize || len(v) < 8 {
					return errCorrupt
				}
				e, err := splitDimensions(v[8:])
				if err != nil {
					return err
				}
				if !f.matches(e.ClientID, e.Domain) || qtype != "" && e.Type != qtype || rcode != "" && e.RCode != rcode {
					continue
				}
				item := LogItem{
					Time:     int64(binary.BigEndian.Uint64(k)) / int64(time.Second),
					ClientID: e.ClientID, Domain: e.Domain, Type: e.Type,
					RCode: e.RCode, Protocol: e.Protocol,
					LatencyMs: float64(binary.BigEndian.Uint64(v)) / float64(time.Millisecond),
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
