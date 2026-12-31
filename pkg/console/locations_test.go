package console

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
)

type locationTransport func(*http.Request) (int, string)

func (f locationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	status, body := f(req)
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func locationsFor(t *testing.T, b browser, ips ...string) map[string]string {
	t.Helper()
	body, err := json.Marshal(map[string][]string{"ips": ips})
	require.NoError(t, err)
	var result map[string]string
	require.NoError(t, json.Unmarshal(b.send(t, "POST", locationPath, string(body), 200).Body.Bytes(), &result))
	return result
}

func TestLocationPublicClientsOnly(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	var mu sync.Mutex
	var sent []string
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.ip2location.io" || len(r.URL.Query()) != 2 || r.URL.Query().Get("format") != "json" {
			t.Errorf("unexpected lookup %v", r.URL)
		}
		sent = append(sent, r.URL.Query().Get("ip"))
		return 200, `{"country_code":"CN","region_name":"Guangxi Zhuangzu","city_name":"Baise","as":"China Telecom"}`
	})
	body := `{"ips":["8.8.8.8"]}`
	browser{handler: c, origin: localOrigin}.send(t, "POST", locationPath, body, 401)
	b.send(t, "POST", locationPath, body, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	b.send(t, "POST", locationPath, `{"ips":true}`, 400)
	b.send(t, "POST", locationPath, `{"ips":[`+strings.Repeat(`"8.8.8.8",`, 50)+`"8.8.8.8"]}`, 400)
	nonPublic := []string{
		"", "invalid", "10.1.2.3", "192.168.1.10", "172.31.255.1", "100.64.1.1",
		"127.0.0.1", "0.0.0.0", "169.254.1.1", "192.0.2.1", "198.18.0.1",
		"203.0.113.8", "224.0.0.1", "255.255.255.255", "::", "::1", "fd00::1",
		"fc00::1", "fe80::1%en0", "ff02::1", "::ffff:192.168.1.10", "2001:db8::1",
		"2001:1::4", "3fff::1", "64:ff9b::c0a8:101", "2002:c0a8:101::1",
	}
	// Even pre-existing valid cache records cannot override the public gate.
	require.NoError(t, c.db.Update(func(tx *bolt.Tx) error {
		bucket, err := tx.CreateBucketIfNotExists(locationBucket)
		if err != nil {
			return err
		}
		data, err := json.Marshal(locationRecord{"Hidden", time.Now().Add(time.Hour).UnixMilli()})
		if err != nil {
			return err
		}
		return bucket.Put([]byte("192.168.1.0/24"), data)
	}))
	require.Empty(t, locationsFor(t, b, nonPublic...))
	require.Empty(t, sent)
	result := locationsFor(t, b, append(nonPublic, "::ffff:180.137.131.72", "180.137.131.73", "2606:4700:4700::1111")...)
	require.Len(t, result, 3)
	for _, ip := range []string{"::ffff:180.137.131.72", "180.137.131.73", "2606:4700:4700::1111"} {
		require.Equal(t, "🇨🇳-Guangxi Zhuangzu-Baise-China Telecom", result[ip])
	}
	require.ElementsMatch(t, []string{"180.137.131.72", "2606:4700:4700::1111"}, sent)
}

func TestLocationExpiryAndRestart(t *testing.T) {
	c, dir := setup(t)
	at := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Second)
	now := at
	var calls atomic.Int32
	mock := locationTransport(func(*http.Request) (int, string) {
		calls.Add(1)
		return 200, `{"country_code":"cn","region_name":" Guangxi ","city_name":"-","as":"China Telecom"}`
	})
	c.locations.client.Transport = mock
	c.locations.now = func() time.Time { return now }
	first := locationsFor(t, login(t, c, testPassword), "180.137.131.72", "2606:4700:1234:ab00::1")
	require.Equal(t, "🇨🇳-Guangxi-China Telecom", first["180.137.131.72"])
	require.EqualValues(t, 2, calls.Load())
	require.NoError(t, c.Close())
	c, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	c.locations.client.Transport = mock
	c.locations.now = func() time.Time { return now }
	b := login(t, c, testPassword)
	expiry := at.Add(30 * 24 * time.Hour)
	now = expiry.Add(-time.Second)
	require.Len(t, locationsFor(t, b, "180.137.131.73", "2606:4700:1234:abff::2"), 2)
	require.EqualValues(t, 2, calls.Load())
	require.Len(t, locationsFor(t, b, "180.137.132.1", "2606:4700:1234:ac00::1"), 2)
	require.EqualValues(t, 4, calls.Load())
	now = expiry
	require.Len(t, locationsFor(t, b, "180.137.131.73"), 1)
	require.EqualValues(t, 5, calls.Load())
	now = now.Add(25 * time.Hour)
	require.NoError(t, c.locations.sweep(now))
	require.NoError(t, c.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(locationBucket)
		require.Nil(t, bucket.Get([]byte("2606:4700:1234:ab00::/56")))
		require.NotEmpty(t, bucket.Get([]byte("180.137.131.0/24")))
		return nil
	}))
}

func TestLocationFailuresAndQuota(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	now := time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour - 30*time.Second)
	c.locations.now = func() time.Time { return now }
	var calls atomic.Int32
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		switch calls.Add(1) {
		case 1:
			return 500, "error"
		case 2:
			return 200, "invalid json"
		case 3:
			return 200, `{"country_code":"-","city_name":" "}`
		case 4:
			return 200, `{"error":{"error_code":10001},"as":"skip"}`
		case 5:
			return 200, `{"as":"Example"}`
		case 6:
			return 429, `{"error":{"error_code":10007}}`
		default:
			return 200, `{"city_name":"Tokyo"}`
		}
	})
	for range 4 {
		require.Empty(t, locationsFor(t, b, "8.8.8.8"))
	}
	require.Equal(t, "Example", locationsFor(t, b, "8.8.8.8")["8.8.8.8"])
	require.Empty(t, locationsFor(t, b, "1.1.1.1"))
	require.Equal(t, map[string]string{"8.8.8.9": "Example"}, locationsFor(t, b, "8.8.8.9", "1.1.1.1"))
	require.EqualValues(t, 6, calls.Load())
	now = now.Add(time.Minute)
	require.Equal(t, "Tokyo", locationsFor(t, b, "1.1.1.1")["1.1.1.1"])
}

func TestLocationBatchesShareWorkOutsideAdminLock(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return 200, `{"as":"Example"}`
	})
	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Go(func() {
			ip := fmt.Sprintf("8.8.4.%d", i)
			body := fmt.Sprintf(`{"ips":[%q]}`, ip)
			req := httptest.NewRequest("POST", localOrigin+apiPath+locationPath, strings.NewReader(body))
			req.AddCookie(b.cookie)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", localOrigin)
			req.Header.Set("X-CSRF-Token", b.csrf)
			w := httptest.NewRecorder()
			c.ServeHTTP(w, req)
			if w.Code != 200 || !strings.Contains(w.Body.String(), ip) {
				t.Errorf("unexpected response %s", w.Body)
			}
		})
	}
	select {
	case <-entered:
		free := c.write.TryLock()
		if free {
			c.write.Unlock()
		}
		close(release)
		require.True(t, free)
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("lookup did not start")
	}
	wg.Wait()
	require.EqualValues(t, 1, calls.Load())
}

func TestLocationCandidatesAcrossPages(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	at := time.Now().Add(-time.Second)
	for _, row := range []struct{ user, protocol, ip string }{
		{"u", "DoH", "8.8.8.8"}, {"", "UDP", "2606:4700:4700::1111"}, {"", "TCP", "10.1.1.1"}, {"", "DoT", "fd00::1"},
	} {
		c.stats.Record(dnsstats.Event{Time: at, ServerID: "main", UserID: row.user, Protocol: row.protocol, Type: "A", RCode: "NOERROR", Domain: "example.test", Details: &dnsstats.LogDetails{ClientIP: row.ip, IncomingECS: "1.1.1.0/24"}})
	}
	params := fmt.Sprintf("?from=%d&to=%d", at.Unix()-60, at.Unix()+60)
	for path, want := range map[string][]string{
		"logs" + params:                              {"8.8.8.8", "2606:4700:4700::1111"},
		"security/client-ips" + params:               nil,
		"security/client-ips" + params + "&userId=u": {"8.8.8.8"},
		"security/non-doh-ips" + params:              {"2606:4700:4700::1111"},
	} {
		var response locationIPs
		require.NoError(t, json.Unmarshal(b.send(t, "GET", path, "", 200).Body.Bytes(), &response))
		require.ElementsMatch(t, want, response.IPs, path)
	}
}

func TestLocationTimeoutDoesNotPoisonCache(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	c.locations.client.Timeout = 25 * time.Millisecond
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		select {
		case <-r.Context().Done():
			return 504, ""
		case <-time.After(2 * time.Second):
			t.Error("client did not cancel slow request")
			return 500, ""
		}
	})
	require.Empty(t, locationsFor(t, b, "8.8.8.8"))
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		return 200, `{"as":"Recovered"}`
	})
	require.Equal(t, "Recovered", locationsFor(t, b, "8.8.8.8")["8.8.8.8"])
}

func TestAnswerLocationsOnlyOnDemand(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	var calls atomic.Int32
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		calls.Add(1)
		if r.URL.Query().Get("ip") != "14.152.80.98" {
			t.Errorf("unexpected address %q", r.URL.Query().Get("ip"))
		}
		return 200, `{"country_code":"CN","region_name":"Guangdong","city_name":"Guangzhou","as":"Example Network"}`
	})
	at := time.Now().Add(-time.Second)
	c.stats.Record(dnsstats.Event{Time: at, Domain: "example.test", Type: "A", RCode: "NOERROR", Details: &dnsstats.LogDetails{
		ClientIP: "10.0.0.1", CacheHit: true, Answers: []dnsstats.Answer{
			{Type: "A", Value: "14.152.80.98", TTL: 9}, {Type: "A", Value: "14.152.80.94", TTL: 9},
		},
	}})
	var page struct {
		dnsstats.LogPage
		locationIPs
	}
	path := fmt.Sprintf("logs?from=%d&to=%d", at.Unix()-60, at.Unix()+60)
	require.NoError(t, json.Unmarshal(b.send(t, "GET", path, "", 200).Body.Bytes(), &page))
	require.Empty(t, page.IPs)
	require.Len(t, page.Items, 1)
	require.Len(t, page.Items[0].Details.Answers, 2)
	require.Zero(t, calls.Load())
	for _, a := range page.Items[0].Details.Answers {
		require.Equal(t, "🇨🇳-Guangdong-Guangzhou-Example Network", locationsFor(t, b, a.Value)[a.Value])
	}
	require.EqualValues(t, 1, calls.Load())
}
