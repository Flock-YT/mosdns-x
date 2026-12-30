package dnsstats

import (
	"bytes"
	"context"
	"encoding/json"
	"hash/maphash"
	"net/netip"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"
)

// One index per segment. Both sets of IPs expire atomically with the logs.
var clientIPBucket = []byte("client-ips-v2")

const (
	publicUserIP byte = iota
	nonDoHIP
)

type ipQuery struct {
	kind byte
	id   string
}

func ipIndexKey(server, user, protocol, raw string) []byte {
	switch protocol {
	case "UDP", "TCP", "DoT", "DoQ":
		ip, err := netip.ParseAddr(raw)
		if err != nil || server == "" {
			return nil
		}
		ip = ip.WithZone("").Unmap()
		if ip.IsUnspecified() || ip.IsMulticast() {
			return nil
		}
		return ip.AppendTo(append(append([]byte{nonDoHIP}, server...), 0))
	default:
		if key := clientIPKey(user, protocol, raw); key != nil {
			return append([]byte{publicUserIP}, key...)
		}
		return nil
	}
}

// IsGlobalUnicast also includes private, shared, documentation and
// benchmarking addresses. Only count public client addresses, never ECS.
var specialIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")
var specialIPv6 = []netip.Prefix{
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:10::/28"), netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func clientIPKey(user, protocol, raw string) []byte {
	if user == "" || (protocol != "DoH" && protocol != "DoH2" && protocol != "DoH3") {
		return nil
	}
	ip := PublicClientIP(raw)
	if !ip.IsValid() {
		return nil
	}
	return ip.AppendTo(append([]byte(user), 0))
}

// PublicClientIP normalizes a client address using the public IP statistics
// policy, independently of the protocol and the presence of a DoH account.
// Invalid and non-public addresses return the zero value.
func PublicClientIP(raw string) netip.Addr {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}
	}
	ip = ip.WithZone("").Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return netip.Addr{}
	}
	reserved := specialIPv4
	if ip.Is6() {
		if !globalIPv6.Contains(ip) {
			return netip.Addr{}
		}
		reserved = specialIPv6
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return netip.Addr{}
		}
	}
	return ip
}

// Build indexes only for new segments. An unindexed, nonempty segment can
// contain older rows or be partially expired. Never index just its tail.
func indexClientIPs(b *bolt.Bucket, events []record) error {
	tx := b.Tx()
	index := tx.Bucket(clientIPBucket)
	if index == nil {
		if b.Sequence() != 0 {
			return nil
		}
		var err error
		index, err = tx.CreateBucket(clientIPBucket)
		if err != nil {
			return err
		}
	}
	counts := make(map[string]uint64)
	for _, e := range events {
		if e.Details == nil {
			continue
		}
		if key := ipIndexKey(e.ServerID, e.UserID, e.Protocol, e.Details.ClientIP); key != nil {
			counts[string(key)]++
		}
	}
	for key, n := range counts {
		if value := index.Get([]byte(key)); value != nil {
			if len(value) != 8 {
				return errCorrupt
			}
			n += be.Uint64(value)
		}
		if err := index.Put([]byte(key), be.AppendUint64(nil, n)); err != nil {
			return err
		}
	}
	return nil
}

func readClientIPs(b *bolt.Bucket, lo, hi []byte, q ipQuery, pairs *domainRanker) error {
	c := b.Cursor()
	first, _ := c.First()
	if first == nil {
		return nil
	}
	last, _ := c.Last()
	// The current hour is also covered if the query includes all its rows.
	if idx := b.Tx().Bucket(clientIPBucket); idx != nil && bytes.Compare(first, lo) >= 0 && bytes.Compare(last, hi) < 0 {
		prefix := []byte{q.kind}
		if q.id != "" {
			prefix = append(append(prefix, q.id...), 0)
		}
		it := idx.Cursor()
		for k, v := it.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = it.Next() {
			if err := pairs.ctx.Err(); err != nil {
				return err
			}
			if len(v) != 8 {
				return errCorrupt
			}
			if err := pairs.add(k[1:], be.Uint64(v), false); err != nil {
				return err
			}
		}
		return nil
	}
	for k, v := c.Seek(lo); k != nil && bytes.Compare(k, hi) < 0; k, v = c.Next() {
		if err := pairs.ctx.Err(); err != nil {
			return err
		}
		if len(k) != logKeySize {
			return errCorrupt
		}
		_, raw, row, err := splitLog(v)
		if err != nil {
			return err
		}
		if raw == nil {
			continue
		}
		fields, err := readDimensions(row)
		if err != nil {
			return err
		}
		id := fields.user
		if q.kind == nonDoHIP {
			id = fields.server
		}
		if (q.id != "" && string(id) != q.id) || len(id) == 0 {
			continue
		}
		var detail struct {
			ClientIP string `json:"clientIp"`
		}
		if err := json.Unmarshal(raw, &detail); err != nil {
			return errCorrupt
		}
		key := ipIndexKey(string(fields.server), string(fields.user), string(fields.protocol), detail.ClientIP)
		if key != nil && key[0] == q.kind {
			if err := pairs.add(key[1:], 1, false); err != nil {
				return err
			}
		}
	}
	return nil
}

const clientIPPageSize = 10

type ClientIPRow struct {
	ServerID  string `json:"serverId,omitempty"`
	UserID    string `json:"userId,omitempty"`
	IP        string `json:"ip,omitempty"`
	Addresses uint64 `json:"addresses"`
	Requests  uint64 `json:"requests"`
}
type ClientIPPage struct {
	Items   []ClientIPRow `json:"items"`
	Total   int           `json:"total"`
	From    int64         `json:"from"`
	To      int64         `json:"to"`
	Storage Storage       `json:"storage"`
}

// ClientIPsContext returns a page of users, or a page of addresses for one user.
// Include configured users even when all their requests were from private IPs.
func (s *Store) ClientIPsContext(ctx context.Context, from, to time.Time, user string, page int, configured []string) (ClientIPPage, error) {
	return s.ipPage(ctx, from, to, ipQuery{publicUserIP, user}, page, configured)
}

// NonDoHRemoteIPs returns individual (server, client address) pairs, including
// private addresses, sorted by request count. Missing IPs are not inferred.
func (s *Store) NonDoHRemoteIPs(ctx context.Context, from, to time.Time, server string, page int) (ClientIPPage, error) {
	return s.ipPage(ctx, from, to, ipQuery{nonDoHIP, server}, page, nil)
}

func (s *Store) ipPage(ctx context.Context, from, to time.Time, q ipQuery, page int, configured []string) (ClientIPPage, error) {
	var result ClientIPPage
	if err := s.commandContext(ctx, request{}); err != nil {
		return result, err
	}
	s.policy.RLock()
	defer s.policy.RUnlock()
	if s.closed {
		return result, os.ErrClosed
	}
	cutoff, _ := s.cutoffs()
	if from.Before(cutoff) {
		from = cutoff
	}
	to = s.endTime(to)
	result = ClientIPPage{Items: []ClientIPRow{}, From: min(from.Unix(), to.Unix()), To: to.Unix(), Storage: s.storage()}
	// Reuse the external merge used for domains. Both passes can spill to
	// private, delete-on-close files, including for very deep pages.
	pairs := domainRanker{dir: s.logs.dir, ctx: ctx, seed: maphash.MakeSeed()}
	sorted := domainRanker{dir: s.logs.dir, ctx: ctx, seed: maphash.MakeSeed()}
	defer pairs.close()
	defer sorted.close()
	lo, hi := stamp(from), stamp(to)
	for _, p := range s.logs.periods(from, to) {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if err := s.logs.visit(p, func(b *bolt.Bucket) error {
			return readClientIPs(b, lo, hi, q, &pairs)
		}); err != nil {
			if ctx.Err() == nil {
				s.problem("IP 明细读取失败，请检查存储目录", 0)
			}
			return result, err
		}
	}
	if q.kind == publicUserIP && q.id == "" {
		for _, id := range configured {
			if err := pairs.add(append([]byte(id), 0), 0, false); err != nil {
				return result, err
			}
		}
	}
	if err := rankClientIPs(&pairs, &sorted, q); err != nil {
		return result, err
	}
	// Use division to avoid allocating or overflowing on a large page number.
	err := sorted.forEach(true, func(key []byte, n, _ uint64) error {
		result.Total++
		if (result.Total-1)/clientIPPageSize != max(1, page)-1 {
			return nil
		}
		if len(key) < 9 {
			return errCorrupt
		}
		item := ClientIPRow{Requests: n}
		if q.kind == nonDoHIP {
			server, ip, ok := bytes.Cut(key[8:], []byte{0})
			if !ok || len(server) == 0 || len(ip) == 0 {
				return errCorrupt
			}
			item.ServerID, item.IP = string(server), string(ip)
		} else if q.id == "" {
			item.UserID, item.Addresses = string(key[8:]), ^be.Uint64(key)
		} else {
			item.IP = string(key[8:])
		}
		result.Items = append(result.Items, item)
		return nil
	})
	return result, err
}

// The first pass coalesces identical user/IP pairs across segments. Sorting
// by complemented count, then ID or IP, gives deterministic descending pages.
func rankClientIPs(pairs, sorted *domainRanker, q ipQuery) error {
	if q.kind == nonDoHIP {
		return pairs.forEach(true, func(key []byte, n, _ uint64) error {
			return sorted.add(append(be.AppendUint64(nil, ^n), key...), n, false)
		})
	}
	var current string
	var addresses, requests uint64
	flush := func() error {
		if current == "" {
			return nil
		}
		return sorted.add(append(be.AppendUint64(nil, ^addresses), current...), requests, false)
	}
	err := pairs.forEach(true, func(key []byte, n, _ uint64) error {
		id, ip, ok := bytes.Cut(key, []byte{0})
		if !ok || len(id) == 0 {
			return errCorrupt
		}
		if q.id != "" {
			return sorted.add(append(be.AppendUint64(nil, ^n), ip...), n, false)
		}
		if current != string(id) {
			if err := flush(); err != nil {
				return err
			}
			current, addresses, requests = string(id), 0, 0
		}
		if len(ip) > 0 {
			addresses++
			requests += n
		}
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}
