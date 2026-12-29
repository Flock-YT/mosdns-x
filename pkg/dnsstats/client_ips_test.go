package dnsstats

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func TestPublicClientAddress(t *testing.T) {
	for _, ip := range []string{"", "bad", "0.0.0.0", "127.0.0.1", "10.1.2.3", "172.16.2.3", "192.168.1.1", "100.127.255.255", "169.254.10.11", "198.18.0.1", "192.0.2.1", "198.51.100.1", "203.0.113.2", "224.1.1.1", "240.1.1.1", "::", "::1", "::ffff:10.1.1.1", "fe80::1%en0", "fd00::1", "ff02::1", "2001:db8::1", "3fff::1"} {
		require.Empty(t, clientIPKey("one", "DoH2", ip), ip)
	}
	require.Equal(t, clientIPKey("one", "DoH", "1.1.1.1"), clientIPKey("one", "DoH3", "::ffff:1.1.1.1"))
	require.Empty(t, clientIPKey("one", "UDP", "1.1.1.1"))
	require.Empty(t, clientIPKey("", "DoH", "1.1.1.1"))
}

func clientQuery(at time.Time, user, ip string) Event {
	e := event(at, user, "test.example")
	e.Details = &LogDetails{ClientIP: ip, IncomingECS: "1.1.1.0/24"}
	return e
}

func TestClientIPPages(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	from, to := now.Add(-3*time.Hour), now.Add(time.Minute)
	var users []string
	for i := range 12 {
		users = append(users, fmt.Sprintf("u%02d", i))
	}
	for i := range 21 {
		e := clientQuery(now, "u00", fmt.Sprintf("8.8.8.%d", i+1))
		e.Protocol = "DoH2"
		s.Record(e)
	}
	e := clientQuery(now.Add(-time.Hour), "u00", "::ffff:8.8.8.2")
	e.Protocol = "DoH3"
	e.Details.CacheHit = true
	s.Record(e)
	e = clientQuery(now.Add(-time.Second), "u00", "8.8.8.2")
	e.RCode = "SERVFAIL"
	s.Record(e)
	s.Record(clientQuery(now, "u01", "8.8.8.2"))
	s.Record(clientQuery(now, "u01", "2606:4700:4700:0:0:0:0:1111"))
	s.Record(clientQuery(now, "u02", "192.168.0.1"))
	s.Record(event(now, "u03", "legacy.example"))
	s.Record(clientQuery(now, "deleted", "1.0.0.1"))
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	get := func(user string, p int) ClientIPPage {
		items, err := s.ClientIPsContext(t.Context(), from, to, user, p, users)
		require.NoError(t, err)
		return items
	}
	result := get("", 1)
	require.Equal(t, 13, result.Total)
	require.Len(t, result.Items, 10)
	require.Equal(t, ClientIPRow{UserID: "u00", Addresses: 21, Requests: 23}, result.Items[0])
	require.Equal(t, ClientIPRow{UserID: "u01", Addresses: 2, Requests: 2}, result.Items[1])
	require.Equal(t, "deleted", result.Items[2].UserID)
	require.Equal(t, ClientIPRow{UserID: "u02"}, result.Items[3])
	require.Len(t, get("", 2).Items, 3)
	require.Empty(t, get("", 3).Items)
	var all []string
	for i, n := range []int{10, 10, 1} {
		result = get("u00", i+1)
		require.Len(t, result.Items, n)
		require.Equal(t, 21, result.Total)
		for _, r := range result.Items {
			require.NotContains(t, all, r.IP)
			all = append(all, r.IP)
		}
	}
	require.Equal(t, ClientIPRow{IP: "8.8.8.2", Requests: 3}, get("u00", 1).Items[0])
	require.Equal(t, "2606:4700:4700::1111", get("u01", 1).Items[0].IP)
	from, to = now.Add(-time.Second), now
	require.Equal(t, []ClientIPRow{{IP: "8.8.8.2", Requests: 1}}, get("u00", 1).Items)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.ClientIPsContext(ctx, from, to, "", 1, nil)
	require.ErrorIs(t, err, context.Canceled)
}

func TestClientIPRetentionAndLegacy(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	cutoff := now.Add(-24 * time.Hour)
	s.Record(clientQuery(cutoff.Add(-time.Second), "u", "1.1.1.1"))
	s.Record(clientQuery(cutoff, "u", "8.8.8.8"))
	s.Record(clientQuery(now, "u", "1.0.0.1"))
	require.NoError(t, s.Close())
	// Simulate an old segment that has usable client IPs but no index.
	db, err := openDB(s.logs.parts[s.logs.period(now)][0].path, false)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket(clientIPBucket) }))
	require.NoError(t, db.Close())
	s = testStore(t, dir)
	s.Record(clientQuery(now, "u", "1.0.0.1"))
	check := func(want []ClientIPRow) {
		page, err := s.ClientIPsContext(t.Context(), now.Add(-7*24*time.Hour), now.Add(time.Minute), "u", 1, nil)
		require.NoError(t, err)
		require.Equal(t, want, page.Items)
	}
	kept := []ClientIPRow{{IP: "1.0.0.1", Requests: 2}, {IP: "8.8.8.8", Requests: 1}}
	check([]ClientIPRow{kept[0], {IP: "1.1.1.1", Requests: 1}, kept[1]})
	require.NoError(t, s.UpdateSettings(Settings{LogDays: 1, StatsDays: 30}, nil))
	s.Record(clientQuery(now, "u", "9.9.9.9"))
	check(kept)
	require.NoError(t, s.UpdateSettings(Settings{LogDays: 7, StatsDays: 30}, nil))
	require.NoError(t, s.Clear("stats"))
	check(kept)
	require.NoError(t, s.Clear("logs"))
	check([]ClientIPRow{})
}

func TestClientIPSpill(t *testing.T) {
	s := testStore(t, t.TempDir())
	// Force both distinct-key aggregation and ordering through the disk merge.
	n := maxDomains + 13
	for i := range n {
		if i%500 == 0 {
			_, err := s.Logs(now, now.Add(time.Minute), "", "", "", "", "", 1)
			require.NoError(t, err)
		}
		s.Record(clientQuery(now, "u", fmt.Sprintf("2606:4700::%x", i+1)))
	}
	s.Record(clientQuery(now, "u", "2606:4700::1"))
	page, err := s.ClientIPsContext(t.Context(), now, now.Add(time.Minute), "u", 1, nil)
	require.NoError(t, err)
	require.Equal(t, n, page.Total)
	require.Equal(t, ClientIPRow{IP: "2606:4700::1", Requests: 2}, page.Items[0])
}
