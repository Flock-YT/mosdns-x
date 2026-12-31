package ipapi_tag

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/stretchr/testify/require"
)

func TestTagMigrationTimeoutAndIsolation(t *testing.T) {
	dir := t.TempDir()
	s, err := pluginstate.Open(dir)
	require.NoError(t, err)
	defer s.Close()
	newCache := func() *plugin {
		pl, err := Init(coremain.NewBP("region", PluginType, nil, nil), &Args{Size: 2, CacheTimeout: 5, SearchURL: "https://example.invalid/${ip}", TagFormat: "${city}"})
		require.NoError(t, err)
		p := pl.(*plugin)
		t.Cleanup(func() { p.Close() })
		return p
	}
	p := newCache()
	path := filepath.Join(dir, "tags.json")
	saved := time.Now().UTC().Add(-time.Minute)
	snap := persistedCache{1, p.Tag(), "other", saved, []persistedEntry{
		{"ip", "192.0.2.1/32", "ip", int64(4 * time.Minute), int64(3 * time.Minute)},
		{"ecs", "192.0.2.1/32", "ecs", int64(4 * time.Minute), int64(3 * time.Minute)},
		{"ecs", "2001:db8::/64", "expired", int64(time.Second), 0},
	}}
	write := func() {
		raw, err := json.Marshal(snap)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	write()
	_, err = p.migrate(path)
	require.Error(t, err)
	snap.ConfigFingerprint = p.configID
	write()
	tbl, err := s.Bind(PluginType, p.Tag(), p.configID, func() ([]pluginstate.Row, error) { return p.migrate(path) })
	require.NoError(t, err)
	require.NoError(t, p.restore(tbl))
	require.Equal(t, 2, p.cache.Len())
	ip := cacheKey{"ip", netip.MustParsePrefix("192.0.2.1/32")}
	ecs := cacheKey{"ecs", ip.prefix}
	require.Equal(t, "ip", p.tagFor(t.Context(), ip))
	require.Equal(t, "ecs", p.tagFor(t.Context(), ecs))
	e, ok := p.cache.Peek(ip)
	require.True(t, ok)
	require.True(t, e.expiresAt.Equal(saved.Add(4*time.Minute)))
	p.storeLocked(ecs, "new")
	require.NoError(t, p.Close())
	q := newCache()
	require.NoError(t, q.restore(tbl))
	require.Equal(t, "new", q.tagFor(t.Context(), ecs))
	require.NoError(t, s.Close())
	q.storeLocked(ip, "RAM")
	q.save()
	require.Equal(t, "RAM", q.tagFor(t.Context(), ip))
}
