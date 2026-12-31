package ipapi_tag

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/lru"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"golang.org/x/sync/singleflight"
)

const PluginType = "ipapi_tag"

func init() { coremain.RegNewPluginFunc(PluginType, Init, func() any { return new(Args) }) }

type Args struct {
	SearchURL    string `yaml:"search_url"`
	TagFormat    string `yaml:"tag_format"`
	Priority     string `yaml:"priority"`
	Size         int    `yaml:"size"`
	CacheTimeout int    `yaml:"cache_timeout"`
}
type templatePart struct{ literal, field string }
type stringTemplate []templatePart

func parseTemplate(s string) (stringTemplate, error) {
	var t stringTemplate
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], "$"+"{")
		if j < 0 {
			t = append(t, templatePart{literal: s[i:]})
			break
		}
		j += i
		if j > i {
			t = append(t, templatePart{literal: s[i:j]})
		}
		end := strings.IndexByte(s[j+2:], '}')
		if end < 0 {
			return nil, fmt.Errorf("unterminated placeholder at byte %d", j)
		}
		end += j + 2
		key := strings.TrimSpace(s[j+2 : end])
		if key == "" {
			return nil, fmt.Errorf("empty placeholder at byte %d", j)
		}
		t = append(t, templatePart{field: key})
		i = end + 1
	}
	return t, nil
}
func (t stringTemplate) render(field func(string) (string, bool)) (string, bool) {
	var b strings.Builder
	for _, p := range t {
		if p.field == "" {
			b.WriteString(p.literal)
			continue
		}
		s, ok := field(p.field)
		if !ok {
			return "", false
		}
		b.WriteString(s)
	}
	return b.String(), true
}

type cacheKey struct {
	kind   string
	prefix netip.Prefix
}
type cacheEntry struct {
	tag                  string
	refreshAt, expiresAt time.Time
	generation           uint64
}
type plugin struct {
	*coremain.BP
	searchURL, tagFormat stringTemplate
	priority             string
	timeout              time.Duration
	client               *http.Client
	configID             string
	mu                   sync.Mutex
	cache                *lru.LRU[cacheKey, cacheEntry]
	generation           uint64
	misses               singleflight.Group
	pending              map[cacheKey]bool
	ctx                  context.Context
	cancel               context.CancelFunc
	closed               bool
	wg                   sync.WaitGroup
	once                 sync.Once
	journal              *pluginstate.Journal[cacheKey, cacheEntry]
}

func Init(bp *coremain.BP, v any) (coremain.Plugin, error) {
	a := v.(*Args)
	a.SearchURL = strings.TrimSpace(a.SearchURL)
	a.TagFormat = strings.TrimSpace(a.TagFormat)
	if a.SearchURL == "" {
		return nil, errors.New("search_url is required")
	}
	if a.TagFormat == "" {
		return nil, errors.New("tag_format is required")
	}
	a.Priority = strings.ToLower(strings.TrimSpace(a.Priority))
	if a.Priority == "" {
		a.Priority = "ecs"
	}
	if a.Priority != "ip" && a.Priority != "ecs" {
		return nil, fmt.Errorf("invalid priority %q, want ecs or ip", a.Priority)
	}
	if a.Size < 0 {
		return nil, fmt.Errorf("invalid size %d, should be greater than zero", a.Size)
	}
	if a.Size == 0 {
		a.Size = 1024
	}
	if a.CacheTimeout < 0 {
		return nil, fmt.Errorf("invalid cache_timeout %d, should be greater than zero", a.CacheTimeout)
	}
	if int64(a.CacheTimeout) > math.MaxInt64/int64(time.Minute) {
		return nil, fmt.Errorf("cache_timeout %d is too large", a.CacheTimeout)
	}
	if a.CacheTimeout == 0 {
		a.CacheTimeout = 43200
	}
	search, err := parseTemplate(a.SearchURL)
	if err != nil {
		return nil, fmt.Errorf("invalid search_url: %w", err)
	}
	found := false
	for _, p := range search {
		if p.field != "" {
			if p.field != "ip" {
				return nil, fmt.Errorf("invalid search_url placeholder %q, only ${ip} is supported", p.field)
			}
			found = true
		}
	}
	if !found {
		return nil, errors.New("search_url must contain ${ip}")
	}
	sample, _ := search.render(func(string) (string, bool) { return "192.0.2.1", true })
	u, err := url.Parse(sample)
	if err != nil {
		return nil, fmt.Errorf("invalid search_url: %w", err)
	}
	if u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("search_url must be an absolute http or https URL")
	}
	format, err := parseTemplate(a.TagFormat)
	if err != nil {
		return nil, fmt.Errorf("invalid tag_format: %w", err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	ctx, cancel := context.WithCancel(context.Background())
	cfg, _ := json.Marshal(struct {
		SearchURL string `json:"search_url"`
		TagFormat string `json:"tag_format"`
		Priority  string `json:"priority"`
	}{a.SearchURL, a.TagFormat, a.Priority})
	p := &plugin{BP: bp, searchURL: search, tagFormat: format, priority: a.Priority, timeout: time.Duration(a.CacheTimeout) * time.Minute, client: &http.Client{Transport: transport}, configID: fmt.Sprintf("%x", sha256.Sum256(cfg)), pending: map[cacheKey]bool{}, ctx: ctx, cancel: cancel}
	p.cache = lru.NewLRU[cacheKey, cacheEntry](a.Size, func(k cacheKey, _ cacheEntry) { p.journal.Removed(k) })
	if bp.M() != nil && bp.M().PluginState() != nil {
		p.enablePersistence(bp.M().PluginState(), a.Size)
	}
	return p, nil
}
func (p *plugin) selectSource(q *query_context.Context) (cacheKey, bool) {
	addr := q.ReqMeta().GetClientAddr().Unmap().WithZone("")
	ip := cacheKey{"ip", netip.PrefixFrom(addr, addr.BitLen())}
	if p.priority == "ip" && addr.IsValid() {
		return ip, true
	}
	if e := dnsutils.GetMsgECS(q.Q()); e != nil && e.SourceScope == 0 {
		a, ok := netip.AddrFromSlice(e.Address)
		a = a.Unmap()
		if ok && ((e.Family == 1 && a.Is4()) || (e.Family == 2 && a.Is6())) && int(e.SourceNetmask) <= a.BitLen() {
			if e.SourceNetmask < 24 {
				return cacheKey{}, false
			}
			return cacheKey{"ecs", netip.PrefixFrom(a, int(e.SourceNetmask)).Masked()}, true
		}
	}
	return ip, addr.IsValid()
}
func cryptoRandomAddr(prefix netip.Prefix) (netip.Addr, error) {
	base := prefix.Masked().Addr().AsSlice()
	if prefix.Bits() == len(base)*8 {
		return prefix.Addr(), nil
	}
	noise := make([]byte, len(base))
	if _, err := rand.Read(noise); err != nil {
		return netip.Addr{}, err
	}
	for i := range base {
		bits := min(max(prefix.Bits()-8*i, 0), 8)
		base[i] |= noise[i] & (0xff >> bits)
	}
	a, _ := netip.AddrFromSlice(base)
	return a, nil
}
func resolveJSONScalar(fields map[string]any, path string) (string, bool) {
	var v any = fields
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return "", false
		}
		v = m[k]
	}
	switch x := v.(type) {
	case string:
		return x, true
	case json.Number:
		return x.String(), true
	case bool:
		return strconv.FormatBool(x), true
	}
	return "", false
}
func (p *plugin) queryAPI(ctx context.Context, key cacheKey) string {
	ip, err := cryptoRandomAddr(key.prefix)
	if err != nil {
		return ""
	}
	u, _ := p.searchURL.render(func(string) (string, bool) { return ip.String(), true })
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Accept", "application/json")
	res, err := p.client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	const limit = 1 << 20
	if res.StatusCode < 200 || res.StatusCode >= 300 || res.ContentLength > limit {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return ""
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var fields map[string]any
	if dec.Decode(&fields) != nil || dec.Decode(new(any)) != io.EOF {
		return ""
	}
	tag, _ := p.tagFormat.render(func(field string) (string, bool) { return resolveJSONScalar(fields, field) })
	return tag
}
func (p *plugin) storeLocked(k cacheKey, tag string) {
	now := time.Now()
	p.generation++
	p.cache.Add(k, cacheEntry{tag, now.Add(p.timeout - p.timeout/20), now.Add(p.timeout), p.generation})
	p.journal.Changed(k)
}
func (p *plugin) tagFor(ctx context.Context, k cacheKey) string {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return ""
	}
	if e, ok := p.cache.Get(k); ok && time.Now().Before(e.expiresAt) {
		if !time.Now().Before(e.refreshAt) && !p.pending[k] {
			p.pending[k] = true
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				tag := p.queryAPI(p.ctx, k)
				p.mu.Lock()
				defer p.mu.Unlock()
				delete(p.pending, k)
				cur, ok := p.cache.Get(k)
				if !p.closed && ok && cur.generation == e.generation && tag != "" {
					p.storeLocked(k, tag)
				}
			}()
		}
		p.mu.Unlock()
		return e.tag
	}
	p.mu.Unlock()
	result := p.misses.DoChan(k.kind+":"+k.prefix.String(), func() (any, error) {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return "", nil
		}
		p.wg.Add(1)
		if e, ok := p.cache.Get(k); ok && time.Now().Before(e.expiresAt) {
			p.mu.Unlock()
			p.wg.Done()
			return e.tag, nil
		}
		p.mu.Unlock()
		defer p.wg.Done()
		tag := p.queryAPI(p.ctx, k)
		p.mu.Lock()
		defer p.mu.Unlock()
		if tag != "" && !p.closed {
			p.storeLocked(k, tag)
		}
		return tag, nil
	})
	select {
	case r := <-result:
		return r.Val.(string)
	case <-ctx.Done():
		return ""
	}
}
func (p *plugin) Exec(ctx context.Context, q *query_context.Context, next executable_seq.ExecutableChainNode) error {
	q.ClearRequestTag()
	if k, ok := p.selectSource(q); ok {
		q.SetRequestTag(p.tagFor(ctx, k))
	}
	return executable_seq.ExecChainNode(ctx, q, next)
}
func (p *plugin) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.cancel()
		p.wg.Wait()
		p.client.CloseIdleConnections()
		p.save()
	})
	return nil
}
