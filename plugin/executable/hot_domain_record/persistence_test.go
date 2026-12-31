package hot_domain_record

import (
	"container/list"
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

func TestDomainMigrationDecayExclusionAndTXT(t *testing.T) {
	dir := t.TempDir()
	s, err := pluginstate.Open(dir)
	require.NoError(t, err)
	defer s.Close()
	legacy := filepath.Join(dir, "hot.json")
	newPlugin := func(exclude ...string) *plugin {
		rules, err := compileDomainExclusions(exclude)
		require.NoError(t, err)
		p := &plugin{BP: coremain.NewBP("hot", PluginType, nil, nil), args: Args{Size: 10}, prefix: "domain:", exclude: rules, entries: map[string]*list.Element{}, capacity: 2048, path: filepath.Join(dir, "export.txt"), stop: make(chan struct{})}
		p.enablePersistence(s, legacy)
		return p
	}
	saved := time.Now().UTC().Add(-30 * time.Minute)
	snap := persistedStatistics{Version: 2, PluginTag: "hot", SavedAt: saved, ModelFingerprint: modelFingerprint(), HadObservations: true}
	for _, name := range []string{"ok.example", "ignore.example", "cold.example"} {
		at := saved
		if name == "cold.example" {
			at = saved.Add(-time.Hour * 25)
		}
		snap.Records = append(snap.Records, domainRecord{Name: name, Count: 8, Requests: 8, UpdatedAt: at, LastSeen: at, Protected: true})
	}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(legacy, raw, 0600))
	p := newPlugin("ignore.example")
	entries, observed := p.snapshot(time.Now())
	require.True(t, observed)
	require.Len(t, entries, 1)
	require.Equal(t, "ok.example", entries[0].Name)
	require.InDelta(t, 4, entries[0].Count, .05)
	p.observe("ok.example", netip.Addr{}, netip.Prefix{}, 0, time.Now())
	p.worker.Add(1)
	go p.runPersistence()
	require.NoError(t, p.Close())
	data, err := os.ReadFile(p.path)
	require.NoError(t, err)
	require.Equal(t, "domain:ok.example\n", string(data))
	p = newPlugin()
	entries, observed = p.snapshot(time.Now())
	require.True(t, observed)
	require.Len(t, entries, 1)
	require.EqualValues(t, 9, entries[0].Requests)
	require.InDelta(t, 5, entries[0].Count, .05)
	p = newPlugin("ok.example")
	require.Empty(t, p.entries)
	require.NoError(t, p.save())
	p = newPlugin()
	require.Empty(t, p.entries, "expired and excluded entries cannot come back from the original snapshot")
	require.True(t, p.observed)
	after, err := os.ReadFile(legacy)
	require.NoError(t, err)
	require.Equal(t, raw, after)
	p.observe("kept.example", netip.Addr{}, netip.Prefix{}, 0, time.Now())
	require.NoError(t, s.Close())
	require.Error(t, p.save())
	require.NotNil(t, p.entries["kept.example"])
}
