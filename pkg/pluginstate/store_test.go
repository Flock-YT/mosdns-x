package pluginstate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func rows(t *testing.T, table *Table) map[string]string {
	t.Helper()
	result := map[string]string{}
	require.NoError(t, table.Read(func(k string, v []byte) error { result[k] = string(v); return nil }))
	return result
}

func TestMigrationAtomicityAndIsolation(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { store.Close() })
	bad := func() ([]Row, error) { return []Row{{"a", []byte("1")}, {"", []byte("2")}}, nil }
	table, err := store.Bind("kind", "alpha", "config", bad)
	require.Nil(t, table)
	require.ErrorIs(t, err, bolt.ErrKeyRequired)
	good := func() ([]Row, error) { return []Row{{"a", []byte("fresh")}}, nil }
	table, err = store.Bind("kind", "alpha", "config", good)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"a": "fresh"}, rows(t, table))
	for _, pair := range [][2]string{{"other", "alpha"}, {"kind", "beta"}} {
		other, err := store.Bind(pair[0], pair[1], "config", nil)
		require.NoError(t, err)
		require.Empty(t, rows(t, other))
	}
	require.NoError(t, table.write([]Row{{Key: "a"}}))
	require.NoError(t, store.Close())
	store, err = Open(dir)
	require.NoError(t, err)
	never := func() ([]Row, error) { t.Fatal("re-imported old data"); return nil, nil }
	for _, config := range []string{"config", "new", "config"} {
		table, err = store.Bind("kind", "alpha", config, never)
		require.NoError(t, err)
		require.Empty(t, rows(t, table))
		require.NoError(t, table.write([]Row{{"a", []byte("1")}}))
	}
	table, err = store.Bind("kind", "broken", "config", func() ([]Row, error) { return []Row{{"a", []byte("1")}}, errors.New("malformed snapshot") })
	require.Error(t, err)
	require.Empty(t, rows(t, table))
	_, err = store.Bind("kind", "broken", "config", never)
	require.NoError(t, err)
}

func TestLegacyFileChecks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snapshot.json")
	var dest struct{ Version int }
	for _, data := range []string{"", "{} {}", "{} hello", "[]", "{\"unknown\":1}"} {
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
		require.Error(t, ReadLegacy(path, &dest))
	}
	require.NoError(t, os.WriteFile(path, []byte("{\"version\":1}"), 0600))
	require.NoError(t, ReadLegacy(path, &dest))
	require.Equal(t, 1, dest.Version)
	alias := filepath.Join(dir, "alias")
	if os.Symlink(path, alias) == nil {
		require.Error(t, ReadLegacy(alias, &dest))
	}
	require.Error(t, ReadLegacy(dir, &dest))
	require.Equal(t, "ecs_cache_example_50d858e0985ecc7f60418aaf0cc5ab587f42c2570a884095a9e8ccacd0f6545c.json", LegacyName("ecs_cache", "example"))
}

func TestIncrementalAndFailedBatch(t *testing.T) {
	s, err := Open(t.TempDir())
	require.NoError(t, err)
	defer s.Close()
	table, err := s.Bind("test", "tag", "fingerprint", nil)
	require.NoError(t, err)
	j := NewJournal[string, int](table)
	var mu sync.Mutex
	data := map[string]int{}
	for i := range 1000 {
		key := fmt.Sprint(i)
		data[key] = i
		j.Changed(key)
	}
	for i := range 2000 {
		key := "transient" + fmt.Sprint(i)
		j.Changed(key)
		j.Removed(key)
	}
	require.Len(t, j.dirty, 1000)
	n := 0
	flush := func(interleave func()) error {
		return j.Flush(&mu, func(k string) int { return data[k] }, func(k string, v int, present bool) (Row, error) {
			n++
			require.True(t, mu.TryLock(), "serialization must happen outside the request lock")
			defer mu.Unlock()
			if interleave != nil {
				interleave()
				interleave = nil
			}
			if !present {
				return Row{Key: k}, nil
			}
			return Encode(k, v)
		})
	}
	require.NoError(t, flush(nil))
	require.Equal(t, 1000, n)
	n = 0
	require.NoError(t, flush(nil))
	require.Zero(t, n)
	for i := range 10 {
		k := fmt.Sprint(i)
		data[k]++
		j.Changed(k)
	}
	require.NoError(t, flush(func() { j.Removed("2"); j.Changed("3"); data["3"] = 42 }))
	require.Equal(t, 10, n)
	require.Equal(t, "4", rows(t, table)["3"])
	require.NoError(t, flush(nil))
	require.Equal(t, 12, n)
	all := rows(t, table)
	require.NotContains(t, all, "2")
	require.Equal(t, "42", all["3"])
	// Simulate a failed write while a new value is evicted and a previously
	// saved key is updated. The following cycle must see the latest contents.
	j.Removed("3")
	j.Changed("x")
	backingDB := table.db
	fake, err := Open(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, fake.Close())
	table.db = fake.db
	require.Error(t, flush(func() { j.Removed("x"); j.Changed("3"); data["3"] = 99 }))
	table.db = backingDB
	require.Equal(t, map[string]bool{"3": true}, j.dirty)
	require.NoError(t, flush(nil))
	require.Equal(t, "99", rows(t, table)["3"])
}
