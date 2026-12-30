package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/sync/singleflight"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
)

const (
	locationPath        = "ip-locations"
	locationConcurrency = 4
)

var locationBucket = []byte("ip-locations-v1")

// Exclude the remaining special-purpose protocol assignments as well as
// non-public clients. The statistics index keeps its existing policy.
var protocolV6 = netip.MustParsePrefix("2001::/23")

func locationIP(raw string) netip.Addr {
	ip := dnsstats.PublicClientIP(raw)
	if protocolV6.Contains(ip) || strings.Contains(raw, "%") {
		return netip.Addr{}
	}
	return ip
}

// Return only eligible addresses to the UI for the asynchronous lookup.
// The batch endpoint checks them again before even constructing cache keys.
type locationIPs struct {
	IPs []string `json:"locationIPs,omitempty"`
}

func (l *locationIPs) add(raw string) {
	if locationIP(raw).IsValid() && !slices.Contains(l.IPs, raw) {
		l.IPs = append(l.IPs, raw)
	}
}

func withLogIPs(page dnsstats.LogPage) any {
	var ips locationIPs
	for _, row := range page.Items {
		if row.Details != nil {
			ips.add(row.Details.ClientIP)
		}
	}
	return struct {
		dnsstats.LogPage
		locationIPs
	}{page, ips}
}

func withLocationIPs(page dnsstats.ClientIPPage) any {
	var ips locationIPs
	for _, row := range page.Items {
		ips.add(row.IP)
	}
	return struct {
		dnsstats.ClientIPPage
		locationIPs
	}{page, ips}
}

type locationCache struct {
	db        *bolt.DB
	now       func() time.Time
	client    http.Client
	slots     chan struct{}
	pending   singleflight.Group
	retryAt   atomic.Int64
	nextSweep atomic.Int64
}

func (l *locationCache) init(db *bolt.DB) {
	l.db = db
	l.now = time.Now
	l.slots = make(chan struct{}, locationConcurrency)
	l.client = http.Client{
		Timeout:       3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type locationRecord struct {
	Label   string
	Expires int64
}

// Clamp to the last day if the target month does not have this day.
func locationExpiry(now time.Time) time.Time {
	now = now.UTC()
	end := time.Date(now.Year(), now.Month()+5, 0, 0, 0, 0, 0, time.UTC)
	return now.AddDate(0, 4, min(0, end.Day()-now.Day()))
}

func (l *locationCache) cached(key string) string {
	var record locationRecord
	err := l.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(locationBucket); b != nil {
			if data := b.Get([]byte(key)); data != nil {
				return json.Unmarshal(data, &record)
			}
		}
		return nil
	})
	if err != nil || record.Expires <= l.now().UnixMilli() {
		return ""
	}
	return record.Label
}

// Sweep on use at most once a day. A dormant console does no background I/O.
// Expiration on reads is independent of the last sweep.
func (l *locationCache) sweep() {
	now, next := l.now(), l.nextSweep.Load()
	if now.Unix() < next || !l.nextSweep.CompareAndSwap(next, now.Add(24*time.Hour).Unix()) {
		return
	}
	_ = l.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(locationBucket)
		if b == nil {
			return nil
		}
		var expired [][]byte
		if err := b.ForEach(func(key, value []byte) error {
			var record locationRecord
			if json.Unmarshal(value, &record) != nil || record.Expires <= now.UnixMilli() {
				expired = append(expired, slices.Clone(key))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range expired {
			if err := b.Delete(key); err != nil {
				return err
			}
		}
		return nil
	})
}

func (l *locationCache) lookup(ctx context.Context, key string, ip netip.Addr) string {
	value, _, _ := l.pending.Do(key, func() (any, error) {
		if label := l.cached(key); label != "" {
			return label, nil
		}
		select {
		case l.slots <- struct{}{}:
			defer func() { <-l.slots }()
		case <-ctx.Done():
			return "", nil
		}
		if ctx.Err() != nil || l.now().Unix() < l.retryAt.Load() {
			return "", nil
		}
		// A started lookup can serve several viewers, even if the first
		// changes pages. The HTTP client enforces its own short timeout.
		label := l.fetch(context.WithoutCancel(ctx), ip)
		if label != "" {
			data, _ := json.Marshal(locationRecord{label, locationExpiry(l.now()).UnixMilli()})
			// A failed cache write must not hide a successful lookup.
			_ = l.db.Update(func(tx *bolt.Tx) error {
				b, err := tx.CreateBucketIfNotExists(locationBucket)
				if err != nil {
					return err
				}
				return b.Put([]byte(key), data)
			})
		}
		return label, nil
	})
	return value.(string)
}

type locationResponse struct {
	Country string `json:"country_code"`
	Region  string `json:"region_name"`
	City    string `json:"city_name"`
	AS      string `json:"as"`
	Error   *struct {
		Code int `json:"error_code"`
	} `json:"error"`
}

func (v locationResponse) label() string {
	parts := make([]string, 0, 4)
	code := strings.ToUpper(strings.TrimSpace(v.Country))
	if len(code) == 2 && code[0] >= 'A' && code[0] <= 'Z' && code[1] >= 'A' && code[1] <= 'Z' {
		parts = append(parts, string([]rune{'🇦' + rune(code[0]-'A'), '🇦' + rune(code[1]-'A')}))
	}
	for _, field := range []string{v.Region, v.City, v.AS} {
		field = strings.TrimSpace(field)
		if field != "" && field != "-" {
			parts = append(parts, field)
		}
	}
	return strings.Join(parts, "-")
}

func (l *locationCache) fetch(ctx context.Context, ip netip.Addr) string {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.ip2location.io/?format=json&ip="+url.QueryEscape(ip.String()), nil)
	if err != nil {
		return ""
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var data locationResponse
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	valid := err == nil && json.Unmarshal(body, &data) == nil
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusPaymentRequired ||
		(data.Error != nil && (data.Error.Code == 10006 || data.Error.Code == 10007)) {
		// Keyless quotas reset at midnight UTC. Local hits stay available.
		l.retryAt.Store(l.now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour).Unix())
		return ""
	}
	if resp.StatusCode != http.StatusOK || !valid || data.Error != nil {
		return ""
	}
	return data.label()
}

func (c *Console) lookupLocations(r *request) (any, error) {
	var input struct {
		IPs []string `json:"ips"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if len(input.IPs) > 50 {
		return nil, invalid("每次最多查询 50 个地址")
	}
	type group struct {
		ip    netip.Addr
		rows  []string
		label string
	}
	groups := make(map[string]*group)
	for _, raw := range input.IPs {
		ip := locationIP(raw)
		if !ip.IsValid() {
			continue
		}
		bits := 56
		if ip.Is4() {
			bits = 24
		}
		key := netip.PrefixFrom(ip, bits).Masked().String()
		if groups[key] == nil {
			groups[key] = &group{ip: ip}
		}
		groups[key].rows = append(groups[key].rows, raw)
	}
	result := make(map[string]string)
	if len(groups) == 0 {
		return result, nil
	}
	c.locations.sweep()
	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for key, g := range groups {
		wg.Go(func() { g.label = c.locations.lookup(ctx, key, g.ip) })
	}
	wg.Wait()
	for _, g := range groups {
		if g.label != "" {
			for _, raw := range g.rows {
				result[raw] = g.label
			}
		}
	}
	return result, nil
}
