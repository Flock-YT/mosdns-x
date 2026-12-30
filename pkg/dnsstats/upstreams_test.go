package dnsstats

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	"github.com/stretchr/testify/require"
)

func TestUpstreamRanking(t *testing.T) {
	dir := t.TempDir()
	s := testStore(t, dir)
	scope := Scope{"main", "one", "Example.Test."}
	at := now.Add(-time.Minute)
	s.Record(event(at, "one", "example.test"))
	for i, result := range []attempt.Outcome{attempt.Failure, attempt.Canceled, attempt.Success, attempt.Success} {
		s.RecordUpstream(at, scope, "b:53", time.Duration(i+1)*time.Millisecond, result)
	}
	s.RecordUpstream(at, scope, "a:53", time.Second, attempt.Failure)
	s.RecordUpstream(at, scope, "c:53", time.Second, attempt.Canceled)
	// Flush, then add to the existing segment index.
	require.Len(t, logs(t, s), 1)
	s.RecordUpstream(now, Scope{"main", "two", "other.test"}, "b:53", time.Millisecond*8, attempt.Success)
	s.RecordUpstream(now, Scope{"lan", "", "example.test"}, "b:53", time.Millisecond, attempt.Success)
	require.NoError(t, s.Close())
	s = testStore(t, dir)

	v := summary(t, s)
	require.EqualValues(t, 1, v.Total)
	require.Zero(t, v.Failed)
	require.Len(t, logs(t, s), 1)
	require.Equal(t, []UpstreamRow{
		{"b:53", 6, 4, 1, 4},
		{"a:53", 1, 0, 1, 0},
		{"c:53", 1, 0, 0, 0},
	}, v.Upstreams)
	for _, tc := range []struct {
		scope Scope
		count uint64
	}{
		{Scope{ServerID: "main"}, 5},
		{Scope{ServerID: "main", UserID: "one"}, 4},
		{Scope{UserID: "two"}, 1},
		{Scope{Domain: "=EXAMPLE.test."}, 5},
		{Scope{Domain: "ample", ServerID: "main"}, 4},
	} {
		got, err := s.SummaryFor(t.Context(), at, now.Add(time.Minute), tc.scope)
		require.NoError(t, err)
		require.Equal(t, tc.count, got.Upstreams[0].Count)
	}
	first, err := s.Summary(at, now, "", "")
	require.NoError(t, err)
	require.Equal(t, UpstreamRow{"b:53", 4, 2, 1, 3.5}, first.Upstreams[0])
	last, err := s.Summary(now, now.Add(time.Second), "", "")
	require.NoError(t, err)
	require.Equal(t, []UpstreamRow{{"b:53", 2, 2, 0, 4.5}}, last.Upstreams)
}

func TestUpstreamLogRetention(t *testing.T) {
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	dir := t.TempDir()
	opts := Settings{LogEnabled: true, LogDays: 3, StatsDays: 1}
	s := withClock(t, dir, opts, &clock)
	old := now.Add(-48 * time.Hour)
	for _, at := range []time.Time{old.Add(-1), old} {
		s.RecordUpstream(at, Scope{}, "dns:53", time.Millisecond, attempt.Success)
	}
	// Even a window entirely outside the summary retention can have upstreams.
	v, err := s.Summary(old.Add(-time.Hour), old.Add(time.Hour), "", "")
	require.NoError(t, err)
	require.EqualValues(t, 2, v.Upstreams[0].Count)
	opts.LogEnabled = false
	opts.LogDays = 2
	require.NoError(t, s.UpdateSettings(opts, nil))
	s.RecordUpstream(now, Scope{}, "paused:53", 0, attempt.Failure)
	require.NoError(t, s.Clear("stats"))
	opts.LogDays = 3
	opts.LogEnabled = true
	require.NoError(t, s.UpdateSettings(opts, nil))
	require.NoError(t, s.Close())
	s = withClock(t, dir, opts, &clock)
	require.Equal(t, []UpstreamRow{{"dns:53", 1, 1, 0, 1}}, summary(t, s).Upstreams)
	clock.Store(now.Add(24*time.Hour + 1).UnixNano())
	require.Empty(t, summary(t, s).Upstreams)
	for _, target := range []string{"logs", "all"} {
		s.RecordUpstream(now, Scope{}, "dns:53", time.Second, attempt.Failure)
		require.Len(t, summary(t, s).Upstreams, 1)
		require.NoError(t, s.Clear(target))
		require.Empty(t, summary(t, s).Upstreams)
	}
}
