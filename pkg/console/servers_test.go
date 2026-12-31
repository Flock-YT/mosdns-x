package console

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	"github.com/stretchr/testify/require"
)

func TestMultiServerAPI(t *testing.T) {
	servers := []Server{{ID: "one", Name: "主服务", HasDoH: true}, {ID: "two", Name: "局域网"}}
	c, err := OpenWithServers(t.TempDir(), testURL, Credentials{Password: testPassword}, servers)
	require.NoError(t, err)
	defer c.Close()
	b := login(t, c, testPassword)
	var info struct{ Servers []Server }
	require.NoError(t, json.Unmarshal(b.send(t, "GET", "session", "", 200).Body.Bytes(), &info))
	require.Equal(t, servers, info.Servers)
	at := time.Now().Add(-time.Second)
	params := fmt.Sprintf("?from=%d&to=%d", at.Add(-time.Minute).Unix(), at.Add(time.Minute).Unix())
	for _, srv := range servers {
		c.stats.RecordUpstream(at, dnsstats.Scope{ServerID: srv.ID, Domain: "dns.test"}, "dns.test:53", 12*time.Millisecond, attempt.Success)
		c.stats.Record(dnsstats.Event{Time: at, ServerID: srv.ID, Protocol: "UDP", Type: "A", RCode: "NOERROR", Domain: "dns.test", Details: &dnsstats.LogDetails{ClientIP: "10.0.0.1"}})
	}
	c.stats.Record(dnsstats.Event{Time: at, ServerID: "one", UserID: "u", Protocol: "DoH", Type: "A", RCode: "NOERROR", Domain: "dns.test", Details: &dnsstats.LogDetails{ClientIP: "1.1.1.1"}})
	for _, route := range []string{"summary", "logs", "security/non-doh-ips"} {
		for _, q := range []string{"", "bad", "one&serverId=two"} {
			b.send(t, "GET", route+params+"&serverId="+q, "", 400)
		}
	}
	for suffix, want := range map[string]int{"": 3, "&serverId=one": 2, "&serverId=two": 1, "&serverId=one&userId=u": 1, "&serverId=two&userId=u": 0} {
		var v dnsstats.Summary
		var rows dnsstats.LogPage
		require.NoError(t, json.Unmarshal(b.send(t, "GET", "summary"+params+suffix, "", 200).Body.Bytes(), &v))
		require.EqualValues(t, want, v.Total)
		if strings.Contains(suffix, "userId=") {
			require.Empty(t, v.Upstreams)
		} else {
			expected := uint64(1)
			if suffix == "" {
				expected = 2
			}
			require.Equal(t, []dnsstats.UpstreamRow{{Name: "dns.test:53", Count: expected, Success: expected, AvgMs: 12}}, v.Upstreams)
		}
		require.NoError(t, json.Unmarshal(b.send(t, "GET", "logs"+params+suffix+"&domain=test&type=A&rcode=NOERROR", "", 200).Body.Bytes(), &rows))
		require.Len(t, rows.Items, want)
	}
	var light dnsstats.Summary
	require.NoError(t, json.Unmarshal(b.send(t, "GET", "summary"+params+"&view=users", "", 200).Body.Bytes(), &light))
	require.Equal(t, []dnsstats.Count{{Name: "u", Count: 1}}, light.Users)
	require.Empty(t, light.Domains)
	require.Empty(t, light.Upstreams)
	var status dnsstats.Summary
	require.NoError(t, json.Unmarshal(b.send(t, "GET", "summary"+params+"&view=storage", "", 200).Body.Bytes(), &status))
	require.Equal(t, light.Storage.Bytes, status.Storage.Bytes)
	require.Positive(t, status.Storage.Bytes)
	require.Empty(t, status.Users)
	var ips dnsstats.ClientIPPage
	require.NoError(t, json.Unmarshal(b.send(t, "GET", "security/non-doh-ips"+params+"&serverId=two", "", 200).Body.Bytes(), &ips))
	require.Equal(t, []dnsstats.ClientIPRow{{ServerID: "two", IP: "10.0.0.1", Requests: 1}}, ips.Items)
	public := b.send(t, "GET", "security/client-ips"+params+"&serverId=two&userId=u", "", 200)
	require.Contains(t, public.Body.String(), "1.1.1.1")
}

func TestPureConsoleAndUpgrade(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	u, token := b.issue(t, "users", `{"name":"test"}`)
	require.NoError(t, c.Close())
	// Simulate the layout before the rollout with a non-empty legacy archive.
	old := filepath.Join(dir, "statistics")
	require.NoError(t, os.Rename(filepath.Join(dir, statisticsDir), old))
	s, err := dnsstats.Open(old, dnsstats.Settings{})
	require.NoError(t, err)
	s.Record(dnsstats.Event{UserID: u.ID, Protocol: "DoH", Domain: "old.example", Type: "A"})
	require.NoError(t, s.Close())
	params := fmt.Sprintf("?from=1&to=%d", time.Now().Add(time.Minute).Unix())
	pure, err := OpenWithServers(dir, "", Credentials{Password: testPassword}, []Server{{ID: "lan"}})
	require.NoError(t, err)
	b = browser{handler: pure, origin: localOrigin}
	loginResult := b.send(t, http.MethodPost, "login", fmt.Sprintf(`{"username":"root","password":%q}`, testPassword), 200)
	var data struct {
		CSRF, PublicURL string
		Servers         []Server
	}
	require.NoError(t, json.Unmarshal(loginResult.Body.Bytes(), &data))
	require.Empty(t, data.PublicURL)
	require.False(t, data.Servers[0].HasDoH)
	b.csrf = data.CSRF
	b.cookie = loginResult.Result().Cookies()[0]
	for _, route := range []string{"users", "users/" + u.ID + "/reset", "users/" + u.ID + "/reveal"} {
		b.send(t, "POST", route, "{}", 400)
	}
	pure.stats.Record(dnsstats.Event{ServerID: "lan", Protocol: "UDP", Domain: "new.example", Type: "A"})
	require.NoError(t, pure.Close())
	c, err = OpenWithServers(dir, testURL, Credentials{Password: testPassword}, []Server{{ID: "main", HasDoH: true}})
	require.NoError(t, err)
	defer c.Close()
	id, ok := c.Authorize(token)
	require.True(t, ok)
	require.Equal(t, u.ID, id)
	b = login(t, c, testPassword)
	for _, route := range []string{"summary", "logs"} {
		raw := b.send(t, "GET", route+params, "", 200).Body.String()
		require.NotContains(t, raw, "old.example")
		require.Contains(t, raw, "new.example")
	}
	oldStorage, err := dnsstats.Open(old, dnsstats.Settings{})
	require.NoError(t, err)
	defer oldStorage.Close()
	records, err := oldStorage.Logs(time.Now().Add(-time.Hour), time.Now().Add(time.Minute), "", "", "", "", "", 10)
	require.NoError(t, err)
	require.Len(t, records.Items, 1)
	require.Equal(t, "old.example", records.Items[0].Domain)
}
