package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
)

const (
	locationPath        = "ip-locations"
	locationConcurrency = 4
)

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

func (c *Console) lookupLocation(ctx context.Context, s *locationSource, key string, ip netip.Addr) string {
	l := &c.locations
	value, _, _ := s.pending.Do(key, func() (any, error) {
		if s.blocked || s != l.source.Load() {
			return "", nil
		}
		if s.ttl() > 0 {
			if label := l.cached(key); label != "" {
				return label, nil
			}
		}
		select {
		case l.slots <- struct{}{}:
			defer func() { <-l.slots }()
		case <-ctx.Done():
			return "", nil
		case <-s.ctx.Done():
			return "", nil
		}
		started := l.now()
		if ctx.Err() != nil || started.Unix() < s.retryAt.Load() || s != l.source.Load() {
			return "", nil
		}
		// Shared, already-started requests are canceled on service shutdown,
		// not when the first of several viewers leaves the page.
		var label string
		if s.settings.Custom {
			label, _ = c.fetchCustom(s.ctx, s, ip)
		} else {
			label = l.fetch(s.ctx, s, ip)
		}
		if label != "" {
			l.put(s, key, label, started)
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

func (l *locationCache) fetch(ctx context.Context, s *locationSource, ip netip.Addr) string {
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
	body, err := io.ReadAll(io.LimitReader(resp.Body, (16<<10)+1))
	valid := err == nil && len(body) <= 16<<10 && json.Unmarshal(body, &data) == nil
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusPaymentRequired ||
		(data.Error != nil && (data.Error.Code == 10006 || data.Error.Code == 10007)) {
		// Keyless quotas reset at midnight UTC. Local hits stay available.
		s.retryAt.Store(l.now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour).Unix())
		return ""
	}
	if resp.StatusCode != http.StatusOK || !valid || data.Error != nil {
		return ""
	}
	label := data.label()
	if len(label) > 512 || strings.ContainsAny(label, "\x00\r\n") {
		return ""
	}
	return label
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
	src := c.locations.source.Load()
	r.w.Header().Set("X-Location-Source", src.name())
	r.w.Header().Set("X-Location-Revision", strconv.FormatUint(src.revision, 10))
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
		if src.settings.Custom {
			key = ip.String()
		}
		if groups[key] == nil {
			groups[key] = &group{ip: ip}
		}
		groups[key].rows = append(groups[key].rows, raw)
	}
	result := make(map[string]string)
	if len(groups) == 0 {
		return result, nil
	}

	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for key, g := range groups {
		wg.Go(func() { g.label = c.lookupLocation(ctx, src, key, g.ip) })
	}
	wg.Wait()
	if src != c.locations.source.Load() {
		return result, nil
	}
	for _, g := range groups {
		if g.label != "" {
			for _, raw := range g.rows {
				result[raw] = g.label
			}
		}
	}
	return result, nil
}
