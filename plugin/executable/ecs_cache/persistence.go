package ecs_cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/miekg/dns"
	"go.uber.org/zap"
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

func ecsSafeCacheFileName(tag string) string {
	var b strings.Builder
	for _, r := range tag {
		if b.Len() >= 64 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if base == "" {
		base = "plugin"
	}
	return fmt.Sprintf("ecs_cache_%s_%x.json", base, sha256.Sum256([]byte(tag)))
}

func (p *ecsCachePlugin) enablePersistence(ctx context.Context) {
	exe, err := os.Executable()
	if err != nil {
		p.persistenceFailure("locate executable", err)
		return
	}
	abs, err := filepath.Abs(exe)
	if err != nil {
		p.persistenceFailure("resolve executable path", err)
		return
	}
	p.path = filepath.Join(filepath.Dir(abs), PluginType, ecsSafeCacheFileName(p.Tag()))
	if err := p.restoreCache(); err != nil {
		p.persistenceFailure("load", err)
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.save()
			}
		}
	}()
}

func (p *ecsCachePlugin) persistenceFailure(operation string, err error) {
	p.mu.Lock()
	p.cache.Clean(func(string, cacheEntry) bool { return true })
	p.mu.Unlock()
	p.L().Warn("ECS cache persistence failed; continuing with an empty cache", zap.String("operation", operation), zap.Error(err))
}
func snapshotECSSlot(slot *cacheSlot, now time.Time) *ecsPersistedCacheSlot {
	if slot == nil || !now.Before(slot.expiresAt) {
		return nil
	}
	return &ecsPersistedCacheSlot{slot.ecs.Family, slot.ecs.SourceNetmask, hex.EncodeToString(slot.ecs.Address), int64(slot.expiresAt.Sub(now)), max(0, int64(slot.refreshAt.Sub(now)))}
}
func (p *ecsCachePlugin) save() {
	if p.path == "" {
		return
	}
	now := p.now()
	snapshot := ecsPersistedCache{1, p.Tag(), ecsCacheConfigFingerprint(), now, []ecsPersistedEntry{}}
	p.mu.Lock()
	p.cache.Clean(func(key string, e cacheEntry) bool {
		rec := ecsPersistedEntry{key, snapshotECSSlot(e.a, now), snapshotECSSlot(e.aaaa, now)}
		if rec.A != nil || rec.AAAA != nil {
			snapshot.Entries = append(snapshot.Entries, rec)
		}
		return false
	})
	p.mu.Unlock()
	if err := writeECSJSONAtomically(p.path, &snapshot); err != nil {
		p.persistenceFailure("save", err)
	}
}
func writeECSJSONAtomically(path string, s *ecsPersistedCache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ecs-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := json.NewEncoder(tmp).Encode(s); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	return syncECSPersistenceDirectory(dir)
}

func (p *ecsCachePlugin) restoreCache() error {
	if err := os.MkdirAll(filepath.Dir(p.path), 0755); err != nil {
		return err
	}
	f, err := os.Open(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var snap ecsPersistedCache
	if err := dec.Decode(&snap); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("invalid trailing JSON")
	}
	if snap.Version != 1 {
		return errors.New("unsupported cache format version")
	}
	if snap.PluginTag != p.Tag() {
		return errors.New("cache plugin tag does not match")
	}
	if snap.ConfigFingerprint != ecsCacheConfigFingerprint() {
		return errors.New("cache configuration fingerprint does not match")
	}
	if snap.SavedAt.IsZero() {
		return errors.New("invalid cache snapshot time")
	}
	now := p.now()
	elapsed := max(now.Sub(snap.SavedAt), 0)
	seen := map[string]bool{}
	for _, rec := range snap.Entries {
		if strings.TrimSpace(rec.Key) == "" || seen[rec.Key] || rec.A == nil && rec.AAAA == nil {
			return errors.New("invalid cache record")
		}
		seen[rec.Key] = true
		a, err := p.restoreECSSlot(rec.A, now, elapsed)
		if err != nil {
			return err
		}
		aaaa, err := p.restoreECSSlot(rec.AAAA, now, elapsed)
		if err != nil {
			return err
		}
		if a != nil || aaaa != nil {
			p.cache.Add(rec.Key, cacheEntry{a, aaaa})
		}
	}
	return nil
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
