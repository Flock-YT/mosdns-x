package ipapi_tag

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"go.uber.org/zap"
)

type persistedCache struct {
	Version           int              `json:"version"`
	PluginTag         string           `json:"plugin_tag"`
	ConfigFingerprint string           `json:"config_fingerprint"`
	SavedAt           time.Time        `json:"saved_at"`
	Entries           []persistedEntry `json:"entries"`
}
type persistedEntry struct {
	Kind               string `json:"kind"`
	Prefix             string `json:"prefix"`
	Tag                string `json:"tag"`
	TTLRemainingNS     int64  `json:"ttl_remaining_ns"`
	RefreshRemainingNS int64  `json:"refresh_remaining_ns"`
}

func (k cacheKey) diskKey() string { return k.kind + ":" + k.prefix.String() }

type storedTag struct {
	Tag                  string
	RefreshAt, ExpiresAt time.Time
}

func (p *plugin) enablePersistence(store *pluginstate.Store, size int) {
	table, err := store.Bind(PluginType, p.Tag(), pluginstate.Fingerprint(p.configID, p.timeout, size), func() ([]pluginstate.Row, error) {
		path, err := pluginstate.LegacyPath("ipapi_tag_cache", PluginType, p.Tag())
		if err != nil {
			return nil, err
		}
		return p.migrate(path)
	})
	if err != nil {
		p.L().Warn("IP tag cache migration or storage unavailable", zap.Error(err))
	}
	if table == nil {
		return
	}
	if err := p.restore(table); err != nil {
		p.L().Warn("IP tag cache restore incomplete", zap.Error(err))
	}
	pluginstate.Periodic(p.ctx, &p.wg, p.save)
}

func parseKey(kind, raw string) (cacheKey, error) {
	prefix, err := netip.ParsePrefix(raw)
	if err != nil || prefix != prefix.Masked() || prefix.Addr().Is4In6() || prefix.String() != raw ||
		kind != "ip" && kind != "ecs" || kind == "ip" && prefix.Bits() != prefix.Addr().BitLen() || kind == "ecs" && prefix.Bits() < 24 {
		return cacheKey{}, errors.New("invalid source prefix")
	}
	return cacheKey{kind, prefix}, nil
}

func (p *plugin) migrate(path string) ([]pluginstate.Row, error) {
	var snap persistedCache
	if err := pluginstate.ReadLegacy(path, &snap); err != nil {
		return nil, err
	}
	now := time.Now()
	if snap.Version != 1 || snap.PluginTag != p.Tag() || snap.ConfigFingerprint != p.configID || snap.SavedAt.IsZero() || snap.SavedAt.After(now) {
		return nil, errors.New("incompatible IP tag cache snapshot")
	}
	elapsed := now.Sub(snap.SavedAt)
	var rows []pluginstate.Row
	seen := map[cacheKey]bool{}
	for _, r := range snap.Entries {
		k, err := parseKey(r.Kind, r.Prefix)
		if err != nil {
			return nil, err
		}
		if seen[k] || r.Tag == "" || r.TTLRemainingNS <= 0 || r.RefreshRemainingNS < 0 || r.RefreshRemainingNS > r.TTLRemainingNS {
			return nil, errors.New("invalid IP tag record")
		}
		seen[k] = true
		ttl := min(time.Duration(r.TTLRemainingNS)-elapsed, p.timeout)
		if ttl <= 0 {
			continue
		}
		row, err := pluginstate.Encode(k.diskKey(), storedTag{r.Tag, now.Add(min(time.Duration(r.RefreshRemainingNS)-elapsed, ttl)), now.Add(ttl)})
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (p *plugin) restore(table *pluginstate.Table) error {
	p.journal = pluginstate.NewJournal[cacheKey, cacheEntry](table)
	now := time.Now()
	var invalid int
	err := table.Read(func(key string, data []byte) error {
		kind, raw, _ := strings.Cut(key, ":")
		k, err := parseKey(kind, raw)
		if err != nil {
			invalid++
			return nil
		}
		p.journal.Loaded(k)
		var r storedTag
		if json.Unmarshal(data, &r) != nil || r.Tag == "" || r.RefreshAt.IsZero() || r.RefreshAt.After(r.ExpiresAt) || r.ExpiresAt.Sub(now) > p.timeout {
			invalid++
			p.journal.Removed(k)
			return nil
		}
		if !r.ExpiresAt.After(now) {
			p.journal.Removed(k)
			return nil
		}
		p.generation++
		p.cache.Add(k, cacheEntry{r.Tag, r.RefreshAt, r.ExpiresAt, p.generation})
		return nil
	})
	if invalid > 0 {
		return errors.Join(err, fmt.Errorf("ignored %d invalid IP tags", invalid))
	}
	return err
}
func (p *plugin) save() {
	if p.journal == nil {
		return
	}
	now := time.Now()
	p.mu.Lock()
	p.cache.Clean(func(_ cacheKey, e cacheEntry) bool { return !now.Before(e.expiresAt) })
	p.mu.Unlock()
	err := p.journal.Flush(&p.mu, func(k cacheKey) cacheEntry { e, _ := p.cache.Peek(k); return e }, func(k cacheKey, e cacheEntry, present bool) (pluginstate.Row, error) {
		if !present {
			return pluginstate.Row{Key: k.diskKey()}, nil
		}
		return pluginstate.Encode(k.diskKey(), storedTag{e.tag, e.refreshAt, e.expiresAt})
	})
	if err != nil {
		p.L().Warn("IP tag cache persistence failed", zap.Error(err))
	}
}
