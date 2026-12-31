package ecs_cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/miekg/dns"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/pluginstate"
)

type ecsPersistedCache struct {
	Version           int                 `json:"version"`
	PluginTag         string              `json:"plugin_tag"`
	ConfigFingerprint string              `json:"config_fingerprint"`
	SavedAt           time.Time           `json:"saved_at"`
	Entries           []ecsPersistedEntry `json:"entries"`
}
type ecsPersistedEntry struct {
	Key  string                 `json:"key"`
	A    *ecsPersistedCacheSlot `json:"a,omitempty"`
	AAAA *ecsPersistedCacheSlot `json:"aaaa,omitempty"`
}
type ecsPersistedCacheSlot struct {
	Family             uint16 `json:"family"`
	SourceNetmask      uint8  `json:"source_netmask"`
	AddressHex         string `json:"address_hex"`
	TTLRemainingNS     int64  `json:"ttl_remaining_ns"`
	RefreshRemainingNS int64  `json:"refresh_remaining_ns"`
}

func ecsCacheConfigFingerprint() string {
	const model = `{"plugin_type":"ecs_cache","model":"logical-key-with-independent-a-and-aaaa-slots-v1"}`
	return fmt.Sprintf("%x", sha256.Sum256([]byte(model)))
}

type slotID struct {
	key  string
	aaaa bool
}

func (k slotID) diskKey() string {
	if k.aaaa {
		return k.key + "6"
	}
	return k.key + "4"
}

type storedSlot struct {
	SavedAt time.Time
	Slot    ecsPersistedCacheSlot
}

func (p *ecsCachePlugin) evicted(key string, _ cacheEntry) {
	p.journal.Removed(slotID{key, false})
	p.journal.Removed(slotID{key, true})
}

func (p *ecsCachePlugin) enablePersistence(ctx context.Context, store *pluginstate.Store, size int) {
	table, err := store.Bind(PluginType, p.Tag(), pluginstate.Fingerprint(ecsCacheConfigFingerprint(), size, p.timeout), func() ([]pluginstate.Row, error) {
		path, err := pluginstate.LegacyPath(PluginType, PluginType, p.Tag())
		if err != nil {
			return nil, err
		}
		return p.migrate(path)
	})
	if err != nil {
		p.L().Warn("ECS cache migration or storage unavailable", zap.Error(err))
	}
	if table == nil {
		return
	}
	if err := p.restore(table); err != nil {
		p.L().Warn("ECS cache restore incomplete", zap.Error(err))
	}
	pluginstate.Periodic(ctx, &p.wg, p.save)
}

func encodeSlot(k slotID, slot *cacheSlot, now time.Time) (pluginstate.Row, error) {
	if slot == nil {
		return pluginstate.Row{Key: k.diskKey()}, nil
	}
	value := ecsPersistedCacheSlot{slot.ecs.Family, slot.ecs.SourceNetmask, hex.EncodeToString(slot.ecs.Address), int64(slot.expiresAt.Sub(now)), max(0, int64(slot.refreshAt.Sub(now)))}
	return pluginstate.Encode(k.diskKey(), storedSlot{now, value})
}

func (p *ecsCachePlugin) migrate(path string) ([]pluginstate.Row, error) {
	var snap ecsPersistedCache
	if err := pluginstate.ReadLegacy(path, &snap); err != nil {
		return nil, err
	}
	now := p.now()
	if snap.Version != 1 || snap.PluginTag != p.Tag() || snap.ConfigFingerprint != ecsCacheConfigFingerprint() || snap.SavedAt.IsZero() || snap.SavedAt.After(now) {
		return nil, errors.New("incompatible ECS cache snapshot")
	}
	var rows []pluginstate.Row
	seen := map[string]bool{}
	for _, rec := range snap.Entries {
		if strings.TrimSpace(rec.Key) == "" || seen[rec.Key] || rec.A == nil && rec.AAAA == nil {
			return nil, errors.New("invalid ECS cache record")
		}
		seen[rec.Key] = true
		for i, r := range []*ecsPersistedCacheSlot{rec.A, rec.AAAA} {
			slot, err := p.restoreECSSlot(r, now, now.Sub(snap.SavedAt))
			if err != nil {
				return nil, err
			}
			if slot != nil {
				row, err := encodeSlot(slotID{rec.Key, i == 1}, slot, now)
				if err != nil {
					return nil, err
				}
				rows = append(rows, row)
			}
		}
	}
	return rows, nil
}

func (p *ecsCachePlugin) restore(table *pluginstate.Table) error {
	p.journal = pluginstate.NewJournal[slotID, *cacheSlot](table)
	now := p.now()
	var invalid int
	err := table.Read(func(key string, data []byte) error {
		if len(key) < 2 || (key[len(key)-1] != '4' && key[len(key)-1] != '6') {
			invalid++
			return nil
		}
		k := slotID{key[:len(key)-1], key[len(key)-1] == '6'}
		p.journal.Loaded(k)
		var r storedSlot
		if json.Unmarshal(data, &r) != nil || r.SavedAt.IsZero() || r.SavedAt.After(now) {
			p.journal.Removed(k)
			invalid++
			return nil
		}
		slot, err := p.restoreECSSlot(&r.Slot, now, now.Sub(r.SavedAt))
		if err != nil || slot == nil {
			p.journal.Removed(k)
			if err != nil {
				invalid++
			}
			return nil
		}
		entry, _ := p.cache.Peek(k.key)
		if k.aaaa {
			entry.aaaa = slot
		} else {
			entry.a = slot
		}
		p.cache.Add(k.key, entry)
		return nil
	})
	if invalid > 0 {
		return errors.Join(err, fmt.Errorf("ignored %d invalid ECS slots", invalid))
	}
	return err
}

func (p *ecsCachePlugin) save() {
	if p.journal == nil {
		return
	}
	now := p.now()
	p.mu.Lock()
	p.cache.Clean(func(key string, e cacheEntry) bool {
		changed := false
		if e.a != nil && !now.Before(e.a.expiresAt) {
			e.a = nil
			changed = true
			p.journal.Removed(slotID{key, false})
		}
		if e.aaaa != nil && !now.Before(e.aaaa.expiresAt) {
			e.aaaa = nil
			changed = true
			p.journal.Removed(slotID{key, true})
		}
		if e.a == nil && e.aaaa == nil {
			return true
		}
		if changed {
			p.cache.Replace(key, e)
		}
		return false
	})
	p.mu.Unlock()
	err := p.journal.Flush(&p.mu, func(k slotID) *cacheSlot {
		e, _ := p.cache.Peek(k.key)
		if k.aaaa {
			return e.aaaa
		}
		return e.a
	}, func(k slotID, slot *cacheSlot, _ bool) (pluginstate.Row, error) {
		return encodeSlot(k, slot, now)
	})
	if err != nil {
		p.L().Warn("ECS cache persistence failed", zap.Error(err))
	}
}
func (p *ecsCachePlugin) restoreECSSlot(s *ecsPersistedCacheSlot, now time.Time, elapsed time.Duration) (*cacheSlot, error) {
	if s == nil {
		return nil, nil
	}
	if s.TTLRemainingNS <= 0 || s.RefreshRemainingNS < 0 || s.RefreshRemainingNS > s.TTLRemainingNS {
		return nil, errors.New("invalid lifetime")
	}
	addr, err := hex.DecodeString(s.AddressHex)
	if err != nil {
		return nil, errors.New("invalid ECS address")
	}
	if s.Family == 0 && len(addr) != 0 || s.Family == 1 && len(addr) != 4 && len(addr) != 16 {
		return nil, errors.New("invalid ECS address")
	}
	ecs := cloneValidECS(&dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: s.Family, SourceNetmask: s.SourceNetmask, Address: addr})
	if ecs == nil {
		return nil, errors.New("invalid ECS metadata")
	}
	ttl := min(time.Duration(s.TTLRemainingNS)-elapsed, p.timeout)
	if ttl <= 0 {
		return nil, nil
	}
	return &cacheSlot{ecs, now.Add(min(time.Duration(s.RefreshRemainingNS)-elapsed, ttl)), now.Add(ttl)}, nil
}
