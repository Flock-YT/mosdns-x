package console

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func locationJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func customDraft() locationDraft {
	return locationDraft{locationSettings: locationSettings{
		Custom: true, URL: "https://geo.example.org/search?address={ip}", Method: "GET",
		Fields: locationFields{Country: "data.countryCode", City: "data.cities.0.name"},
	}}
}

func TestLocationSettingsAndPreview(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	var calls atomic.Int32
	const key = "geolocation-test-secret"
	mock := locationTransport(func(r *http.Request) (int, string) {
		calls.Add(1)
		if r.URL.Host != "geo.example.org" || r.Header.Get("Authorization") != "Bearer "+key || r.URL.Query().Get("address") == "" {
			t.Error("unexpected provider or credentials")
		}
		return 200, `{"data":{"countryCode":"jp","cities":[{"name":"Tokyo"}]}}`
	})
	c.locations.client.Transport = mock
	d := customDraft()
	d.Secret = key
	d.Headers = map[string]string{"Authorization": "Bearer {key}"}
	d.CacheDays = 2
	body := locationJSON(t, d)
	browser{handler: c, origin: localOrigin}.send(t, "PUT", locationSettingsPath, body, 401)
	b.send(t, "PUT", locationSettingsPath, body, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	res := b.send(t, "PUT", locationSettingsPath, body, 200)
	require.NotContains(t, res.Body.String(), key)
	require.Contains(t, res.Body.String(), `"hasSecret":true`)
	for _, route := range []string{locationSettingsPath, "audit", "session"} {
		require.NotContains(t, b.send(t, "GET", route, "", 200).Body.String(), key)
	}
	d.Secret = ""
	d.Keep = true
	preview := func(ip string) string { return locationJSON(t, map[string]any{"ip": ip, "draft": d}) }
	b.send(t, "POST", locationTestPath, preview("10.0.0.1"), 400)
	require.Zero(t, calls.Load())
	require.JSONEq(t, `{"label":"🇯🇵-Tokyo"}`, b.send(t, "POST", locationTestPath, preview("8.8.8.8"), 200).Body.String())
	require.Equal(t, "🇯🇵-Tokyo", locationsFor(t, b, "8.8.8.8")["8.8.8.8"])
	b.send(t, "POST", locationTestPath, preview("8.8.8.8"), 200)
	require.EqualValues(t, 3, calls.Load())
	d.URL = "https://another.example.org/{ip}"
	b.send(t, "POST", locationTestPath, preview("8.8.8.8"), 400)
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 400)
	require.EqualValues(t, 3, calls.Load())
	require.NoError(t, c.Close())
	raw, err := os.ReadFile(filepath.Join(dir, "console.db"))
	require.NoError(t, err)
	require.NotContains(t, string(raw), key)
	c, err = Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	c.locations.client.Transport = mock
	b = login(t, c, testPassword)
	require.NotEmpty(t, locationsFor(t, b, "8.8.8.8"))
	require.EqualValues(t, 3, calls.Load())
	b.send(t, "POST", locationSettingsPath+"/clear", `{"confirm":true}`, 200)
	require.NotEmpty(t, locationsFor(t, b, "8.8.8.8"))
	require.EqualValues(t, 4, calls.Load())
	d = customDraft()
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		calls.Add(1)
		if r.URL.Host != "geo.example.org" {
			t.Error("unexpected fallback")
		}
		return 429, "limited"
	})
	require.Empty(t, locationsFor(t, b, "8.8.8.8", "8.8.8.9", "8.8.8.9"))
	require.EqualValues(t, 6, calls.Load())
	require.Empty(t, c.locations.cached("8.8.8.8"))
}

func TestLocationNoCacheScriptAndFailure(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	var calls atomic.Int32
	d := customDraft()
	d.Method = "POST"
	d.Prepare = `return {headers:{"X-Time":String(Date.now())},params:{lang:"zh"},body:JSON.stringify({ip:input.ip})}`
	d.Parse = `const [region,city] = input.text.split("|");return {region,city}`
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.Host != "geo.example.org" || r.Header.Get("X-Time") == "" || r.URL.Query().Get("lang") != "zh" || !strings.Contains(string(body), r.URL.Query().Get("address")) {
			t.Error("incorrect script request")
		}
		calls.Add(1)
		return 200, "浙江|杭州"
	})
	for range 2 {
		values := locationsFor(t, b, "8.8.8.8", "8.8.8.8", "8.8.8.9")
		require.Equal(t, "浙江-杭州", values["8.8.8.8"])
		require.Equal(t, "浙江-杭州", values["8.8.8.9"])
	}
	require.EqualValues(t, 4, calls.Load())
	require.Empty(t, c.locations.cached("8.8.8.8"))
	d.Parse = "throw Error('secret error')"
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	require.Empty(t, locationsFor(t, b, "8.8.8.8"))
	require.EqualValues(t, 5, calls.Load())
}

func TestLocationScriptLimits(t *testing.T) {
	var result locationFields
	for _, source := range []string{
		"while (true) {}",
		"function loop() {return 1 + loop()} return loop()",
		"return {label: 'x'.repeat(32<<20)}",
		"return {label: 'x'.repeat(20<<10)}",
		"return {label: process.env.TEST}",
		"return fetch('https://example.invalid')",
		"return {url:'not allowed'}",
	} {
		require.Error(t, runLocationScript(t.Context(), source, nil, &result), source)
	}
	require.NoError(t, runLocationScript(t.Context(), `return {label:"recovered"}`, nil, &result))
	require.Equal(t, "recovered", result.Label)
}

func TestLocationNoPrivateDestinationOrRedirect(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:443", "[::1]:443", "10.0.0.1:443", "169.254.169.254:443", "[::ffff:127.0.0.1]:443", "168.63.129.16:443"} {
		_, err := dialLocation(context.Background(), "tcp", addr)
		require.ErrorContains(t, err, "公网 IP")
	}
	for _, url := range []string{"http://api.example.org", "https://user:pw@api.example.org", "https://localhost", "https://{ip}.example.org", "https://10.1.1.1", "https://[::1]", "https://a.example.org?key=plain&ip={ip}"} {
		d := customDraft()
		d.URL = url + "/{ip}"
		require.Error(t, d.validate(), url)
	}
	d := customDraft()
	d.Headers = map[string]string{"Host": "internal"}
	require.Error(t, d.validate())
	c, _ := setup(t)
	defer c.Close()
	require.ErrorIs(t, c.locations.client.CheckRedirect(nil, nil), http.ErrUseLastResponse)
}

func TestLocationLegacyMigrationAndOfflineCleanup(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	d := customDraft()
	d.Secret = "a-test-secret"
	d.Headers = map[string]string{"X-Api-Key": "{key}"}
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	before := time.Now().Add(2 * time.Second).UnixMilli()
	require.NoError(t, c.db.Update(func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucket([]byte("ip-locations-v1")); err != nil {
			return err
		}
		b, err := tx.CreateBucket(locationBucket)
		if err != nil {
			return err
		}
		idx, err := tx.CreateBucket(expiryBucket)
		if err != nil {
			return err
		}
		for key, expiry := range map[string]int64{"old": 1, "soon": before, "valid": before + 60000} {
			value, _ := json.Marshal(locationRecord{"example", expiry})
			if err := b.Put([]byte(key), value); err != nil {
				return err
			}
			if err := idx.Put(locationExpiryKey(expiry, key), nil); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, c.Close())
	require.NoError(t, os.Remove(filepath.Join(dir, tokenKeyFile)))
	dns, err := OpenDNS(dir)
	require.NoError(t, err)
	require.Nil(t, dns.locations.source.Load())
	require.Nil(t, dns.locations.client.Transport)
	require.NoError(t, dns.db.View(func(tx *bolt.Tx) error {
		require.Nil(t, tx.Bucket([]byte("ip-locations-v1")))
		b := tx.Bucket(locationBucket)
		require.Nil(t, b.Get([]byte("old")))
		require.NotNil(t, b.Get([]byte("valid")))
		return nil
	}))
	require.Eventually(t, func() bool {
		var gone bool
		_ = dns.db.View(func(tx *bolt.Tx) error {
			gone = tx.Bucket(locationBucket).Get([]byte("soon")) == nil
			return nil
		})
		return gone
	}, 4*time.Second, 20*time.Millisecond)
	require.NoError(t, dns.Close())
	c, err = Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) { t.Error("missing key must not trigger fallback"); return 500, "" })
	require.NoFileExists(t, filepath.Join(dir, tokenKeyFile))
	require.Empty(t, locationsFor(t, login(t, c, testPassword), "8.8.8.8"))
}

func TestLocationOldResponseIgnoredAfterSwitch(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	started, release := make(chan struct{}), make(chan struct{})
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		close(started)
		<-release
		return 200, `{"city_name":"Old"}`
	})
	done := make(chan string, 1)
	old := c.locations.source.Load()
	go func() {
		done <- c.lookupLocation(t.Context(), old, "8.8.8.0/24", locationIP("8.8.8.8"))
	}()
	<-started
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, customDraft()), 200)
	close(release)
	<-done
	require.ErrorIs(t, old.ctx.Err(), context.Canceled)
	require.Empty(t, c.locations.cached("8.8.8.0/24"))
}

func TestLocationScriptKeyAndInputIsolation(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	d := customDraft()
	const key = "geo_test_secret_for_request"
	d.Secret = key
	d.Prepare = `return {params: {lang: "zh", token: "{key}"}, headers: {"X-Api-Key": "{key}"}}`
	d.Parse = `return {label: input.data.city || "Unknown"}`
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		if r.Header.Get("X-Api-Key") != key || r.URL.Query().Get("token") != key {
			t.Error("missing host-supplied script credential")
		}
		return 200, `{"__proto__":{"city":"Inherited"}}`
	})
	require.Equal(t, "Unknown", locationsFor(t, b, "8.8.8.8")["8.8.8.8"])
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		return 200, `{"city":"` + key + `"}`
	})
	require.Empty(t, locationsFor(t, b, "8.8.8.8"))
}

func TestLocationInvalidSelectionDoesNotEnableBuiltIn(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	d := customDraft()
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		t.Error("invalid test draft reached a provider")
		return 200, "{}"
	})
	for _, body := range []string{`{}`, `null`, `{"custom": null}`, `{"url":"https://example.org"}`} {
		b.send(t, "PUT", locationSettingsPath, body, 400)
		b.send(t, "POST", locationTestPath, `{"ip":"8.8.8.8","draft":`+body+`}`, 400)
	}
	b.send(t, "POST", locationTestPath, `{"ip":"8.8.8.8"}`, 400)
	require.Equal(t, "custom", c.locations.source.Load().name())
	require.NoError(t, c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(locationConfigBucket).Put(locationSettingsKey, []byte(`{"custom":false}`))
	}))
	require.NoError(t, c.Close())
	c, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	c.locations.client.Transport = locationTransport(func(*http.Request) (int, string) {
		t.Error("invalid configuration reached a provider")
		return 200, "{}"
	})
	require.Empty(t, locationsFor(t, login(t, c, testPassword), "8.8.8.8"))
	require.True(t, c.locations.source.Load().blocked)
}

func TestLocationCustomTTLAndDisable(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	var calls atomic.Int32
	now := time.Now().Add(time.Hour).Truncate(time.Second)
	c.locations.now = func() time.Time { return now }
	c.locations.client.Transport = locationTransport(func(r *http.Request) (int, string) {
		if r.URL.Host != "geo.example.org" {
			t.Error("unexpected provider")
		}
		calls.Add(1)
		return 200, `{"data":{"cities":[{"name":"Tokyo"}]}}`
	})
	d := customDraft()
	d.CacheDays = 2
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	for _, delay := range []time.Duration{0, 48*time.Hour - time.Millisecond, time.Millisecond} {
		now = now.Add(delay)
		require.Len(t, locationsFor(t, b, "8.8.8.8", "8.8.8.9"), 2)
	}
	require.EqualValues(t, 4, calls.Load())
	d.CacheDays = 0
	b.send(t, "PUT", locationSettingsPath, locationJSON(t, d), 200)
	require.Empty(t, c.locations.cached("8.8.8.8"))
	for range 2 {
		require.Len(t, locationsFor(t, b, "8.8.8.8"), 1)
	}
	require.EqualValues(t, 6, calls.Load())
	require.Empty(t, c.locations.cached("8.8.8.8"))
}
