package ipapi_tag

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go.uber.org/zap"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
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

func (p *plugin) enablePersistence() {
	exe, err := os.Executable()
	if err != nil {
		p.persistenceFailure(err)
		return
	}
	tag := p.Tag()
	var b strings.Builder
	for _, r := range tag {
		if b.Len() >= 64 {
			break
		}
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if base == "" {
		base = "plugin"
	}
	p.path = filepath.Join(filepath.Dir(exe), "ipapi_tag_cache", fmt.Sprintf("ipapi_tag_%s_%x.json", base, sha256.Sum256([]byte(tag))))
	if err := p.restore(); err != nil {
		p.persistenceFailure(err)
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-t.C:
				p.save()
			}
		}
	}()
}
func (p *plugin) persistenceFailure(err error) {
	p.mu.Lock()
	p.cache.Clean(func(cacheKey, cacheEntry) bool { return true })
	p.mu.Unlock()
	p.L().Warn("ipapi tag cache persistence failed", zap.Error(err))
}
func (p *plugin) save() {
	if p.path == "" {
		return
	}
	now := time.Now()
	snap := persistedCache{1, p.Tag(), p.configID, now, []persistedEntry{}}
	p.mu.Lock()
	p.cache.Clean(func(k cacheKey, e cacheEntry) bool {
		if now.Before(e.expiresAt) {
			snap.Entries = append(snap.Entries, persistedEntry{k.kind, k.prefix.String(), e.tag, int64(e.expiresAt.Sub(now)), max(0, int64(e.refreshAt.Sub(now)))})
		}
		return false
	})
	p.mu.Unlock()
	if err := writeJSONAtomically(p.path, &snap); err != nil {
		p.persistenceFailure(err)
	}
}
func writeJSONAtomically(path string, snap *persistedCache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ipapi-cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(snap); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncPersistenceDirectory(dir)
}
func (p *plugin) restore() error {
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
	var snap persistedCache
	if err := dec.Decode(&snap); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("multiple JSON values")
	}
	if snap.Version != 1 || snap.PluginTag != p.Tag() || snap.ConfigFingerprint != p.configID || snap.SavedAt.IsZero() {
		return errors.New("incompatible cache snapshot")
	}
	now := time.Now()
	elapsed := max(now.Sub(snap.SavedAt), 0)
	seen := map[cacheKey]bool{}
	for _, r := range snap.Entries {
		prefix, err := netip.ParsePrefix(r.Prefix)
		if err != nil || prefix != prefix.Masked() || prefix.Addr().Is4In6() {
			return errors.New("invalid source prefix")
		}
		if r.Kind != "ip" && r.Kind != "ecs" || r.Kind == "ip" && prefix.Bits() != prefix.Addr().BitLen() || r.Kind == "ecs" && prefix.Bits() < 24 {
			return errors.New("invalid source prefix")
		}
		k := cacheKey{r.Kind, prefix}
		if seen[k] || r.Tag == "" || r.TTLRemainingNS <= 0 || r.RefreshRemainingNS < 0 || r.RefreshRemainingNS > r.TTLRemainingNS {
			return errors.New("invalid cache record")
		}
		seen[k] = true
		ttl := min(time.Duration(r.TTLRemainingNS)-elapsed, p.timeout)
		if ttl <= 0 {
			continue
		}
		p.generation++
		p.cache.Add(k, cacheEntry{r.Tag, now.Add(min(time.Duration(r.RefreshRemainingNS)-elapsed, ttl)), now.Add(ttl), p.generation})
	}
	return nil
}
