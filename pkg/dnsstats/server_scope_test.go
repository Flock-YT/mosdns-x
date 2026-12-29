package dnsstats

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func serverEvent(at time.Time, server, protocol, ip string) Event {
	e := clientQuery(at, "", ip)
	e.ServerID, e.Protocol = server, protocol
	return e
}

func TestServerScope(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	ctx := t.Context()
	from, to := now.Add(-time.Minute), now.Add(time.Minute)
	const ip = "192.168.1.8"
	// All events have the same timestamp, name, and type. Only the service
	// and protocol should partition the minute and the IP index.
	for i := range 4 {
		s.Record(serverEvent(now, "lan", "TCP", ip))
		if i < 3 {
			s.Record(serverEvent(now, "main", "UDP", "::ffff:"+ip))
		}
		if i < 2 {
			e := serverEvent(now, "main", "DoH2", "8.8.8.8")
			e.UserID = "eric"
			s.Record(e)
		}
	}
	s.Record(Event{Time: now, ServerID: "main", Rejected: true, UserID: "must-not-persist"})
	s.Record(Event{Time: now, ServerID: "main", Malformed: true, Domain: "invalid.test"})
	s.RecordCache(now, Cache{Name: "cache", Queries: 14, Hits: 3})
	for _, tc := range []struct {
		scope                         Scope
		count, live, active, rejected int
	}{
		{Scope{}, 9, 9, 1, 1},
		{Scope{ServerID: "main"}, 5, 5, 1, 1},
		{Scope{ServerID: "main", UserID: "eric", Domain: "=TEST.example."}, 2, 5, 1, 1},
		{Scope{ServerID: "lan"}, 4, 4, 0, 0},
		{Scope{ServerID: "lan", UserID: "eric"}, 0, 4, 0, 0},
	} {
		v, err := s.SummaryFor(ctx, from, to, tc.scope)
		require.NoError(t, err)
		require.EqualValues(t, tc.count, v.Total)
		require.Equal(t, float64(tc.live)/10, v.LiveQPS)
		require.Equal(t, tc.active, v.Active)
		require.Len(t, v.Users, tc.active)
		if v.Active != 0 {
			require.Equal(t, Count{Name: "eric", Count: 2}, v.Users[0])
		}
		require.EqualValues(t, tc.rejected, v.Rejected)
		require.EqualValues(t, tc.rejected, v.Malformed)
		require.Len(t, v.Caches, 1)
		if tc.count > 0 {
			require.EqualValues(t, tc.count, v.Domains[0].Count)
		}
		var rows []LogItem
		cursor := ""
		for {
			page, err := s.LogsFor(ctx, from, to, tc.scope, "A", "NOERROR", cursor, 2)
			require.NoError(t, err)
			for _, row := range page.Items {
				if tc.scope.ServerID != "" {
					require.Equal(t, tc.scope.ServerID, row.ServerID)
				}
				if row.Protocol != "DoH2" {
					require.Empty(t, row.UserID)
				}
			}
			rows = append(rows, page.Items...)
			if page.NextCursor == "" {
				break
			}
			require.NotEqual(t, cursor, page.NextCursor)
			cursor = page.NextCursor
		}
		require.Len(t, rows, tc.count)
	}
	require.NoError(t, s.Close())
	s = testStore(t, dir)
	require.EqualValues(t, 9, summary(t, s).Total)
	pairs, err := s.NonDoHRemoteIPs(ctx, from, to, "", 1)
	require.NoError(t, err)
	require.Equal(t, []ClientIPRow{{ServerID: "lan", IP: ip, Requests: 4}, {ServerID: "main", IP: ip, Requests: 3}}, pairs.Items)
	public, err := s.ClientIPsContext(ctx, from, to, "eric", 1, nil)
	require.NoError(t, err)
	require.Equal(t, []ClientIPRow{{IP: "8.8.8.8", Requests: 2}}, public.Items)
	e := serverEvent(now, "second", "DoH3", "8.8.8.8")
	e.UserID = "eric"
	s.Record(e)
	v := summary(t, s)
	require.Equal(t, 1, v.Active)
	require.EqualValues(t, 3, v.Users[0].Count)
}

func TestNonDoHIndexAndRetention(t *testing.T) {
	s := testStore(t, t.TempDir())
	cutoff := now.Add(-24 * time.Hour)
	for _, p := range []string{"UDP", "TCP", "DoT", "DoQ"} {
		e := serverEvent(cutoff, "a", p, "fd00::1")
		e.RCode = "SERVFAIL"
		e.Details.CacheHit = true
		s.Record(e)
	}
	s.Record(serverEvent(cutoff.Add(-time.Second), "a", "UDP", "192.168.1.1"))
	s.Record(serverEvent(now, "a", "TCP", ""))
	s.Record(serverEvent(now, "a", "DoH", "10.0.0.1"))
	s.Record(serverEvent(now, "a", "UDP", "invalid"))
	for i := range 12 {
		s.Record(serverEvent(now, "b", "TCP", fmt.Sprintf("10.0.0.%d", i+1)))
	}
	read := func(start time.Time, id string, page int) ClientIPPage {
		p, err := s.NonDoHRemoteIPs(t.Context(), start, now.Add(time.Minute), id, page)
		require.NoError(t, err)
		return p
	}
	all := now.Add(-48 * time.Hour)
	require.Equal(t, 14, read(all, "", 1).Total)
	require.Equal(t, 12, read(all, "b", 1).Total)
	require.Len(t, read(all, "b", 2).Items, 2)
	want := []ClientIPRow{{ServerID: "a", IP: "fd00::1", Requests: 4}}
	require.Equal(t, want, read(cutoff, "a", 1).Items)
	require.NoError(t, s.UpdateSettings(Settings{LogDays: 1, StatsDays: 30}, nil))
	require.NoError(t, s.UpdateSettings(Settings{LogDays: 7, StatsDays: 30}, nil))
	s.Record(serverEvent(now, "a", "UDP", "10.1.1.1"))
	require.Equal(t, want, read(all, "a", 1).Items)
	require.NoError(t, s.Clear("stats"))
	require.Equal(t, want, read(all, "a", 1).Items)
	require.NoError(t, s.Clear("logs"))
	require.Empty(t, read(all, "", 1).Items)
}
