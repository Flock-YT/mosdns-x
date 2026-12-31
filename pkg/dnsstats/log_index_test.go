package dnsstats

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func TestMixedLogIndexes(t *testing.T) {
	s := testStore(t, t.TempDir())
	s.logs.maxSize = 1
	at := now.Truncate(time.Hour).Add(time.Second)
	for part := range 3 {
		for i := range 300 {
			e := event(at.Add(time.Duration(i%4)*time.Second), fmt.Sprintf("user-%d", i%7), fmt.Sprintf("host-%d.example", i%5))
			e.ServerID = fmt.Sprintf("srv-%d", i%3)
			e.Latency = time.Duration(300*part+i) * time.Millisecond
			if i%2 == 0 {
				e.Type = "AAAA"
			}
			s.Record(e)
		}
		require.NoError(t, s.command(request{}))
	}
	from, to := at.Add(time.Second), at.Add(3*time.Second)
	read := func(scope Scope, qtype string) []LogItem {
		t.Helper()
		var rows []LogItem
		cursor := ""
		for {
			page, err := s.LogsFor(t.Context(), from, to, scope, qtype, "", cursor, 7)
			require.NoError(t, err)
			rows = append(rows, page.Items...)
			if page.NextCursor == "" {
				return rows
			}
			require.NotEqual(t, cursor, page.NextCursor)
			require.LessOrEqual(t, len(rows), 900)
			cursor = page.NextCursor
		}
	}
	all := read(Scope{}, "")
	require.Len(t, all, 450)
	check := func() {
		t.Helper()
		for _, scope := range []Scope{
			{ServerID: "srv-2"}, {UserID: "user-4"}, {Domain: "=Host-1.Example."},
			{UserID: "user-1", ServerID: "srv-2", Domain: "=host-3.example"}, {Domain: "-4."}, {Domain: "=none"},
		} {
			for _, qtype := range []string{"", "AAAA"} {
				var expected []LogItem
				for _, e := range all {
					if (fields{server: []byte(e.ServerID), user: []byte(e.UserID), domain: []byte(e.Domain)}).matches(scope.filter()) && (qtype == "" || qtype == e.Type) {
						expected = append(expected, e)
					}
				}
				require.Equal(t, expected, read(scope, qtype), "%+v %s", scope, qtype)
			}
		}
	}
	check()
	// Close fully so no writer is using the segment files.
	require.NoError(t, s.Close())
	parts := s.logs.parts[s.logs.period(at)]
	require.Len(t, parts, 3)
	for i, part := range parts {
		db, err := openDB(part.path, false)
		require.NoError(t, err)
		err = db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(bucketName)
			idx := logIndex(b)
			if idx == nil {
				return fmt.Errorf("index missing")
			}
			switch i {
			case 0:
				return tx.DeleteBucket(logIndexBucket) // pre-upgrade
			case 1: // old writer advanced the sequence, but did not update the index
				return idx.SetSequence(idx.Sequence() - 1)
			}
			return nil
		})
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	s = testStore(t, s.dir)
	i := 0
	require.NoError(t, s.logs.visit(s.logs.period(at), func(b *bolt.Bucket) error {
		if (logIndex(b) != nil) != (i == 2) {
			return fmt.Errorf("bad coverage in part %d", i)
		}
		i++
		return nil
	}))
	check()
	s.policy.Lock()
	err := s.logs.purge(from)
	s.policy.Unlock()
	require.NoError(t, err)
	check()
}

// A full scan would still pass result-equivalence checks. Count the candidates
// actually returned to the filter, including time bounds and exact prefixes.
func TestSparseLogIndexCandidates(t *testing.T) {
	s := testStore(t, t.TempDir())
	const count = 4000
	for i := range count {
		e := event(now, fmt.Sprintf("user%d", i%500), fmt.Sprintf("host%d.example", i%1000))
		e.ServerID = fmt.Sprintf("server%d", i%200)
		s.Record(e)
	}
	require.NoError(t, s.command(request{}))
	require.Zero(t, s.storage().Dropped)
	for _, tc := range []struct {
		scope Scope
		want  int
	}{
		{Scope{Domain: "=host100.example"}, 4},
		{Scope{UserID: "user42"}, 8},
		{Scope{ServerID: "server55"}, 20},
		{Scope{Domain: "host100"}, count},
	} {
		n := 0
		err := s.logs.visit(s.logs.period(now), func(b *bolt.Bucket) error {
			c := newLogCursor(b, tc.scope.filter().logPrefix(), stamp(now), stamp(now.Add(time.Nanosecond)))
			for {
				k, _, err := c.prev()
				if err != nil || k == nil {
					return err
				}
				n++
			}
		})
		require.NoError(t, err)
		require.Equal(t, tc.want, n, tc.scope)
	}
}
