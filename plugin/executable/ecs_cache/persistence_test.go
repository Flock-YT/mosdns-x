package ecs_cache

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/stretchr/testify/require"
)

func TestECSMigrationAndReopen(t *testing.T) {
	now := time.Now().UTC()
	newCache := func() *ecsCachePlugin {
		pl, err := Init(coremain.NewBP("alpha", PluginType, nil, nil), &Args{Size: 1, CacheTimeout: 5})
		require.NoError(t, err)
		p := pl.(*ecsCachePlugin)
		p.now = func() time.Time { return now }
		t.Cleanup(func() { p.Close() })
		return p
	}
	p := newCache()
	dir := t.TempDir()
	path := filepath.Join(dir, "cache.json")
	snap := ecsPersistedCache{1, "alpha", ecsCacheConfigFingerprint(), now.Add(-time.Minute), []ecsPersistedEntry{
		{"key", &ecsPersistedCacheSlot{1, 24, "c0000200", int64(time.Minute), 0}, &ecsPersistedCacheSlot{2, 64, "20010db8000000000000000000000000", int64(3 * time.Minute), int64(2 * time.Minute)}},
	}}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	s, err := pluginstate.Open(dir)
	require.NoError(t, err)
	defer s.Close()
	table, err := s.Bind(PluginType, "alpha", "model", func() ([]pluginstate.Row, error) { return p.migrate(path) })
	require.NoError(t, err)
	require.NoError(t, p.restore(table))
	require.Nil(t, p.lookup("key", false, nil))
	require.Equal(t, "2001:db8::", p.lookup("key", true, nil).Address.String())
	ecs := &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: net.IP{192, 0, 2, 0}}
	require.NotNil(t, p.lookup("key", false, ecs))
	require.NoError(t, p.Close())
	now = now.Add(2 * time.Minute)
	p = newCache()
	require.NoError(t, p.restore(table))
	require.Nil(t, p.lookup("key", true, nil))
	require.Equal(t, "192.0.2.0", p.lookup("key", false, nil).Address.String())
	p.lookup("replacement", false, ecs)
	p.save()
	persisted := []string{}
	require.NoError(t, table.Read(func(k string, _ []byte) error { persisted = append(persisted, k); return nil }))
	require.Equal(t, []string{"replacement4"}, persisted)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, raw, after)
	require.NoError(t, s.Close())
	p.lookup("unwritten", false, ecs)
	p.save()
	require.NotNil(t, p.lookup("unwritten", false, nil))
}
