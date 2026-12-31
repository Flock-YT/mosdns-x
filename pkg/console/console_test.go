package console

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

const (
	testURL      = "https://resolver.test/dns-query"
	localOrigin  = "http://127.0.0.1:9090"
	testPassword = "test console password"
)

type browser struct {
	handler http.Handler
	origin  string
	cookie  *http.Cookie
	csrf    string
}

func setup(t *testing.T) (*Console, string) {
	t.Helper()
	dir := t.TempDir()
	c, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	return c, dir
}

func (b browser) send(t *testing.T, method, path, body string, status int, customize ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, b.origin+apiPath+path, strings.NewReader(body))
	req.Header.Set("Origin", b.origin)
	req.Header.Set("Content-Type", "application/json")
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	if b.csrf != "" {
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	for _, f := range customize {
		f(req)
	}
	w := httptest.NewRecorder()
	b.handler.ServeHTTP(w, req)
	require.Equal(t, status, w.Code, "%s %s: %s", method, path, w.Body)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.True(t, json.Valid(w.Body.Bytes()))
	return w
}

func login(t *testing.T, c *Console, password string) browser {
	t.Helper()
	b := browser{handler: c, origin: localOrigin}
	w := b.send(t, "POST", "login", fmt.Sprintf(`{"username":"root","password":%q}`, password), 200)
	var data struct{ CSRF, PublicURL string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
	require.NotEmpty(t, data.CSRF)
	require.Equal(t, testURL, data.PublicURL)
	b.csrf = data.CSRF
	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	b.cookie = cookies[0]
	require.True(t, b.cookie.HttpOnly)
	require.Equal(t, http.SameSiteStrictMode, b.cookie.SameSite)
	require.False(t, b.cookie.Secure)
	return b
}

func (b browser) issue(t *testing.T, path, body string) (user, string) {
	t.Helper()
	w := b.send(t, "POST", path, body, 200)
	var data struct {
		User user
		URL  string
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
	token, ok := strings.CutPrefix(data.URL, testURL+"/")
	require.True(t, ok)
	require.Len(t, token, 43)
	require.NotEmpty(t, data.User.ID)
	require.NotEqual(t, token, data.User.ID)
	return data.User, token
}

func TestAccessLifecycle(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	_, ok := c.Authorize(randomToken())
	require.False(t, ok)
	first, tok := b.issue(t, "users", `{"name":"  张三  "}`)
	second, tok2 := b.issue(t, "users", `{"name":"李四"}`)
	path := "users/" + first.ID
	require.Equal(t, "张三", first.Name)
	require.NotEqual(t, first.ID, second.ID)
	require.NotEqual(t, tok, tok2)
	for _, bad := range []string{"", first.ID, tok + "=", tok[:42], randomToken(), tok + "/"} {
		_, ok := c.Authorize(bad)
		require.False(t, ok)
	}
	check := func(token, want string) {
		t.Helper()
		id, ok := c.Authorize(token)
		require.Equal(t, want != "", ok)
		require.Equal(t, want, id)
	}
	check(tok, first.ID)
	c.Seen(first.ID, tok)
	b.send(t, "POST", "users", `{"name":"李四"}`, 409)
	b.send(t, "POST", "users", `{"name":"   "}`, 400)
	b.send(t, "POST", "users", `{"name":"new","enabled":false}`, 400)
	b.send(t, "POST", "users", `{"name":"new"}{}`, 400)
	b.send(t, "PATCH", path, `{"name":"小张"}`, 200)
	b.send(t, "PATCH", path, `{"enabled":false}`, 200)
	check(tok, "")
	check(tok2, second.ID)
	b.send(t, "PATCH", path, `{"enabled":true}`, 200)
	check(tok, first.ID)
	reset, next := b.issue(t, path+"/reset", "{}")
	require.Equal(t, first.ID, reset.ID)
	require.Equal(t, "小张", reset.Name)
	require.Zero(t, reset.LastSeen)
	c.Seen(first.ID, tok)
	require.Zero(t, c.current.Load().user(c.current.Load().Users[first.ID]).LastSeen)
	check(tok, "")
	check(next, first.ID)
	c.Seen(first.ID, next)
	for _, path := range []string{"users", "audit", "settings", "session"} {
		w := b.send(t, "GET", path, "", 200)
		for _, secret := range []string{tok, tok2, next, testPassword, b.cookie.Value} {
			require.NotContains(t, w.Body.String(), secret)
		}
	}
	require.NoError(t, c.Close())
	data, err := os.ReadFile(filepath.Join(dir, "console.db"))
	require.NoError(t, err)
	for _, secret := range []string{tok, tok2, next, testPassword, b.cookie.Value, b.csrf} {
		require.False(t, bytes.Contains(data, []byte(secret)))
	}
	c, err = Open(dir, testURL, Credentials{Password: "offline reset password"})
	require.NoError(t, err)
	defer c.Close()
	b.handler = c
	b.send(t, "GET", "users", "", 401)
	b.send(t, "POST", "login", `{"username":"root","password":"test console password"}`, 401)
	b = login(t, c, "offline reset password")
	check(tok, "")
	check(next, first.ID)
	require.Positive(t, c.current.Load().user(c.current.Load().Users[first.ID]).LastSeen)
	b.send(t, "DELETE", path, "", 200)
	check(next, "")
	check(tok2, second.ID)
	newUser, _ := b.issue(t, "users", `{"name":"小张"}`)
	require.NotEqual(t, newUser.ID, first.ID)
}

func TestSessionProtection(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	anon := browser{handler: c, origin: localOrigin}
	for _, path := range []string{"users", "audit", "settings", "session", "summary", "logs", "security/client-ips"} {
		anon.send(t, "GET", path, "", 401)
	}
	anon.send(t, "POST", "login", "{}", 403, func(r *http.Request) { r.Header.Del("Origin") })
	anon.send(t, "POST", "login", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:9091") })
	anon.send(t, "POST", "login", "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	anon.send(t, "POST", "login", strings.Repeat("a", 8193), 400)
	anon.send(t, "POST", "users", "{}", 401)
	a := login(t, c, testPassword)
	b := login(t, c, testPassword)
	a.send(t, "GET", "session", "", 200)
	a.send(t, "POST", "users", "{}", 403, func(r *http.Request) { r.Header.Set("X-CSRF-Token", b.csrf) })
	a.send(t, "POST", "users", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://wrong.test") })
	a.send(t, "POST", "password", "{}", 404)
	anon.send(t, "POST", "login", `{"password":"test console password"}`, 401)
	anon.send(t, "POST", "login", `{"username":"root"}`, 401)
	anon.send(t, "POST", "login", `{"username":"admin","password":"test console password"}`, 401)
	anon.send(t, "POST", "login", `{"username":"root","password":"test console password"}`, 200)
	a.send(t, "POST", "logout", "{}", 200)
	a.send(t, "GET", "session", "", 401)
	b.send(t, "GET", "session", "", 200)
	key := sha256.Sum256([]byte(b.cookie.Value))
	entry := c.sessions.active[key]
	entry.expires = time.Now().Add(-time.Hour)
	c.sessions.active[key] = entry
	b.send(t, "GET", "session", "", 401)
	for i := 0; i < 5; i++ {
		anon.send(t, "POST", "login", `{"username":"wrong","password":"test console password"}`, 401)
	}
	anon.send(t, "POST", "login", `{"username":"root","password":"test console password"}`, 429)
}

func TestLoginAppearance(t *testing.T) {
	c, dir := setup(t)
	const path = "settings/login"
	const on = `{"generic":true}`
	const off = `{"generic":false}`
	visitor := browser{handler: c, origin: localOrigin}
	checkLoginPage := func(style string) {
		t.Helper()
		w := visitor.send(t, "GET", "session", "", 401)
		require.JSONEq(t, `{"error":"请先登录"}`, w.Body.String())
		require.Equal(t, style, w.Header().Get("X-Login-Style"))
		require.Empty(t, w.Result().Cookies())
	}
	checkLoginPage("default")
	visitor.send(t, "GET", path, "", 401)
	visitor.send(t, "PUT", path, on, 401)
	admin := login(t, c, testPassword)
	other := login(t, c, testPassword)
	admin.send(t, "PUT", path, on, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	admin.send(t, "PUT", path, on, 403, func(r *http.Request) { r.Header.Del("Origin") })
	for _, body := range []string{"{}", `{"generic":null}`, `{"generic":1}`, `{"generic":true,"logDays":1}`} {
		admin.send(t, "PUT", path, body, 400)
	}
	require.JSONEq(t, off, admin.send(t, "GET", path, "", 200).Body.String())
	require.JSONEq(t, on, admin.send(t, "PUT", path, on, 200).Body.String())
	checkLoginPage("generic")
	require.JSONEq(t, on, other.send(t, "GET", path, "", 200).Body.String())
	require.Equal(t, "generic", other.send(t, "POST", "logout", "{}", 200).Header().Get("X-Login-Style"))
	require.Equal(t, "generic", other.send(t, "GET", "users", "", 401).Header().Get("X-Login-Style"))
	require.JSONEq(t, `{"logDays":7,"statsDays":30,"logEnabled":true}`, admin.send(t, "GET", "settings", "", 200).Body.String())
	admin.send(t, "PUT", "settings", `{"logDays":8,"statsDays":30,"logEnabled":true}`, 200)
	require.NoError(t, c.Close())

	reopened, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer reopened.Close()
	visitor.handler = reopened
	checkLoginPage("generic")
	admin = login(t, reopened, testPassword)
	require.JSONEq(t, off, admin.send(t, "PUT", path, off, 200).Body.String())
	require.Equal(t, "default", admin.send(t, "POST", "logout", "{}", 200).Header().Get("X-Login-Style"))
	checkLoginPage("default")
}

func TestReverseProxy(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := browser{handler: c, origin: "https://admin.test"}
	proxy := func(r *http.Request) {
		r.TLS = nil
		r.RemoteAddr = "[::1]:4567"
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	login := `{"username":"root","password":"test console password"}`
	b.send(t, "POST", "login", login, 403, proxy, func(r *http.Request) { r.RemoteAddr = "192.0.2.1:443" })
	b.send(t, "POST", "login", login, 403, proxy, func(r *http.Request) { r.Header.Del("X-Forwarded-Proto") })
	w := b.send(t, "POST", "login", login, 200, proxy)
	b.cookie = w.Result().Cookies()[0]
	require.True(t, b.cookie.Secure)
	b.send(t, "GET", "session", "", 200, proxy)
	b.origin = localOrigin
	b.send(t, "GET", "session", "", 401)
}

func TestPrivateProxySession(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	cfg := reverseproxy.Config{TrustedProxies: []string{"172.30.0.2"}}
	require.NoError(t, cfg.Validate(false, ""))
	b := browser{handler: cfg.WrapPanel(c), origin: "https://admin.test:9443"}
	proxy := func(r *http.Request) {
		r.TLS = nil
		r.RemoteAddr = "172.30.0.2:1234"
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	w := b.send(t, "POST", "login", `{"username":"root","password":"test console password"}`, 200, proxy)
	b.cookie = w.Result().Cookies()[0]
	require.True(t, b.cookie.Secure)
	b.send(t, "GET", "session", "", 200, proxy)
	b.send(t, "POST", "logout", "{}", 403, proxy)
	b.send(t, "POST", "login", "{}", 403, proxy, func(r *http.Request) {
		r.Header.Set("Origin", "https://admin.test")
	})
	b.origin = "https://other.test:9443"
	b.send(t, "GET", "session", "", 401, proxy)
}

func TestStoreClosedOrDamaged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "console.db")
	_, err := Open(dir, testURL, Credentials{})
	require.Error(t, err)
	require.NoFileExists(t, path)
	for _, value := range []string{"first\nsecond", strings.Repeat(" ", 16), strings.Repeat("x", 257)} {
		_, err := Open(dir, testURL, Credentials{Password: value})
		require.Error(t, err)
		require.NoFileExists(t, path)
	}
	c, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	b := login(t, c, testPassword)
	alice, token := b.issue(t, "users", `{"name":"张三"}`)
	// Simulate a transaction failure and verify that the old snapshot survives.
	require.NoError(t, c.db.Close())
	b.send(t, "PATCH", "users/"+alice.ID, `{"enabled":false}`, 500)
	b.send(t, "POST", "users/"+alice.ID+"/reset", "{}", 500)
	b.send(t, "POST", "users", `{"name":"未保存的用户"}`, 500)
	b.send(t, "PUT", "settings", `{"logDays":12,"statsDays":30,"logEnabled":false}`, 500)
	b.send(t, "PUT", "settings/login", `{"generic":true}`, 500)
	require.JSONEq(t, `{"generic":false}`, b.send(t, "GET", "settings/login", "", 200).Body.String())
	require.NotContains(t, b.send(t, "GET", "users", "", 200).Body.String(), "未保存的用户")
	require.JSONEq(t, `{"logDays":7,"statsDays":30,"logEnabled":true}`, b.send(t, "GET", "settings", "", 200).Body.String())
	// Logging in to clear statistics must remain possible if the audit write fails.
	b = login(t, c, testPassword)
	b.send(t, "POST", "clear", `{"target":"all","confirm":true}`, 200)
	require.Contains(t, b.send(t, "GET", "summary?from=1&to=60", "", 200).Body.String(), "审计记录写入失败")
	b.send(t, "POST", "logout", "{}", 200)
	b.send(t, "GET", "session", "", 401)
	_, ok := c.Authorize(token)
	require.True(t, ok)
	require.NoError(t, c.Close())
	db, err := bolt.Open(path, 0600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket(controlBucket)
		b := bytes.Clone(bucket.Get(stateKey))
		b[0] ^= 1
		return bucket.Put(stateKey, b)
	}))
	require.NoError(t, db.Close())
	_, err = Open(dir, testURL, Credentials{Password: testPassword})
	require.ErrorIs(t, err, errCorrupt)
	require.NoError(t, os.Truncate(path, 0))
	_, err = Open(dir, testURL, Credentials{Password: testPassword})
	require.ErrorIs(t, err, errCorrupt)
}

func TestIncompatibleStoreIsNotReinitialized(t *testing.T) {
	for _, version := range []string{"v1", "v2"} {
		t.Run(version, func(t *testing.T) {
			dir := t.TempDir()
			db, created, err := openControlDB(dir, true)
			require.NoError(t, err)
			require.True(t, created)
			require.NoError(t, db.Update(func(tx *bolt.Tx) error {
				if _, err := tx.CreateBucket(auditBucket); err != nil {
					return err
				}
				b, err := tx.CreateBucket(controlBucket)
				if err != nil {
					return err
				}
				return b.Put([]byte(version), []byte("previous record"))
			}))
			require.NoError(t, db.Close())

			path := filepath.Join(dir, "console.db")
			before, err := os.ReadFile(path)
			require.NoError(t, err)
			_, err = Open(dir, testURL, Credentials{Password: testPassword})
			require.ErrorIs(t, err, errCorrupt)
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestConcurrentAuthorization(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	alice, token := b.issue(t, "users", `{"name":"张三"}`)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	defer func() { close(stop); wg.Wait() }()
	for range 3 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if id, ok := c.Authorize(token); ok {
						c.Seen(id, token)
					}
				}
			}
		})
	}
	for i := range 12 {
		enabled := i%2 == 0
		b.send(t, "PATCH", "users/"+alice.ID, fmt.Sprintf(`{"enabled":%t}`, enabled), 200)
		_, ok := c.Authorize(token)
		require.Equal(t, enabled, ok)
	}
}

func TestStatisticsEndpoints(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	require.JSONEq(t, `{"logDays":7,"statsDays":30,"logEnabled":true}`, b.send(t, "GET", "settings", "", 200).Body.String())
	b.send(t, "PUT", "settings", `{"logDays":0,"statsDays":30,"logEnabled":true}`, 400)
	b.send(t, "PUT", "settings", `{"logDays":1,"statsDays":30,"logEnabled":true}`, 409)
	b.send(t, "PUT", "settings", `{"logDays":7,"statsDays":10,"logEnabled":false}`, 409)
	b.send(t, "GET", "summary?from=111&to=111", "", 400)
	b.send(t, "GET", "logs?from=1&to=20&limit=201", "", 400)
	b.send(t, "GET", "logs?from=1&to=20&cursor=bad", "", 400)
	b.send(t, "GET", "security/client-ips?from=1&to=20&page=0", "", 400)
	start := time.Now().Truncate(time.Hour)
	params := fmt.Sprintf("?from=%d&to=%d", start.Unix(), start.Add(time.Hour).Unix())
	c.Stats().Record(dnsstats.Event{Time: start.Add(time.Second), UserID: "user", Type: "A", RCode: "NOERROR", Domain: "example.test", Protocol: "DoH", Details: &dnsstats.LogDetails{ClientIP: "8.8.4.4"}})
	settings := `{"logDays":1,"statsDays":60,"logEnabled":false,"confirm":true}`
	b.send(t, "PUT", "settings", settings, 200)
	c.Stats().Record(dnsstats.Event{Time: start.Add(2 * time.Second), UserID: "user", Type: "A", RCode: "NOERROR", Domain: "example.test", Protocol: "DoH"})
	summary := b.send(t, "GET", "summary"+params+"&domain=%3Dexample.test&userId=user", "", 200)
	var result struct{ Total int }
	require.NoError(t, json.Unmarshal(summary.Body.Bytes(), &result))
	require.Equal(t, 2, result.Total)
	logs := b.send(t, "GET", "logs"+params+"&type=A&rcode=NOERROR", "", 200)
	require.Equal(t, 1, strings.Count(logs.Body.String(), "example.test"))
	ips := "security/client-ips" + params
	require.Contains(t, b.send(t, "GET", ips, "", 200).Body.String(), `"addresses":1`)
	require.NotContains(t, b.send(t, "GET", ips, "", 200).Body.String(), "8.8.4.4")
	require.Contains(t, b.send(t, "GET", ips+"&userId=user", "", 200).Body.String(), "8.8.4.4")
	b.send(t, "POST", "clear", `{"target":"all"}`, 400)
	b.send(t, "POST", "clear", `{"target":"logs","confirm":true}`, 200)
	require.NotContains(t, b.send(t, "GET", "logs"+params, "", 200).Body.String(), "example.test")
	require.NotContains(t, b.send(t, "GET", ips+"&userId=user", "", 200).Body.String(), "8.8.4.4")
	require.Contains(t, b.send(t, "GET", "summary"+params, "", 200).Body.String(), "example.test")
	require.NoError(t, c.Close())
	c, err := Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	b = login(t, c, testPassword)
	require.JSONEq(t, `{"logDays":1,"statsDays":60,"logEnabled":false}`, b.send(t, "GET", "settings", "", 200).Body.String())
}

func TestCombinedUserPatchAudit(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	bob, token := b.issue(t, "users", `{"name":"王五"}`)
	for _, change := range []struct{ patch, from, to string }{
		{`{"name":"小王","enabled":false}`, "王五", "小王"},
		{`{"name":"老王","enabled":true}`, "小王", "老王"},
	} {
		b.send(t, "PATCH", "users/"+bob.ID, change.patch, 200)
		w := b.send(t, "GET", "audit", "", 200)
		var data struct{ Entries []auditEntry }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &data))
		require.NotEmpty(t, data.Entries)
		detail := data.Entries[0].Detail
		for _, part := range []string{bob.ID, change.from, change.to, "停用", "启用"} {
			require.Contains(t, detail, part)
		}
		require.NotContains(t, w.Body.String(), token)
	}
}

func TestLogsIncludeWriteFailureEvenWhenEmpty(t *testing.T) {
	c, dir := setup(t)
	defer c.Close()
	b := login(t, c, testPassword)
	require.NoError(t, os.Remove(filepath.Join(dir, statisticsDir, "logs")))
	now := time.Now()
	c.Stats().Record(dnsstats.Event{Time: now, UserID: "user", Domain: "hidden.test", Type: "A", Protocol: "DoH", RCode: "NOERROR"})
	for _, query := range []string{fmt.Sprintf("from=%d&to=%d", now.Unix()-1, now.Unix()+1), "from=1&to=2"} {
		w := b.send(t, "GET", "logs?"+query, "", 200)
		var page dnsstats.LogPage
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &page))
		require.Empty(t, page.Items)
		require.EqualValues(t, 1, page.Storage.Dropped)
		require.NotZero(t, page.Storage.LastDrop)
		require.Contains(t, page.Storage.LastError, "明细写入失败")
		require.NotContains(t, w.Body.String(), dir)
		require.NotContains(t, w.Body.String(), "hidden.test")
	}
}

func TestManageToken(t *testing.T) {
	c, dir := setup(t)
	b := login(t, c, testPassword)
	const token = "Home_One-2026"
	body := `{"name":"Home","token":"` + token + `"}`
	w := b.send(t, "POST", "users", body, 200)
	var result struct {
		User user
		URL  string
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Equal(t, testURL+"/"+token, result.URL)
	id := result.User.ID
	path := "users/" + id
	reveal := path + "/reveal"
	anon := browser{handler: c, origin: localOrigin}
	anon.send(t, "POST", reveal, "{}", 401)
	b.send(t, "POST", reveal, "{}", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	b.send(t, "POST", "users/missing/reveal", "{}", 404)
	b.send(t, "PATCH", path, `{"name":"Home 2"}`, 200)
	require.Contains(t, b.send(t, "POST", reveal, "{}", 200).Body.String(), result.URL)
	for _, bad := range []string{"abcdefg", "bad token", "user/test", "https://dns.test/path", "Token中文", strings.Repeat("a", 129), token} {
		b.send(t, "POST", path+"/reset", fmt.Sprintf(`{"token":%q}`, bad), 400)
	}
	got, ok := c.Authorize(token)
	require.True(t, ok)
	require.Equal(t, id, got)
	_, ok = c.Authorize(strings.ToLower(token))
	require.False(t, ok)
	b.send(t, "PATCH", path, `{"enabled":false}`, 200)
	b.send(t, "POST", "users", `{"name":"Another","token":"Home_One-2026"}`, 409)
	other, random := b.issue(t, "users", `{"name":"Another","token":""}`)
	b.send(t, "POST", "users/"+other.ID+"/reset", `{"token":"Home_One-2026"}`, 409)
	got, ok = c.Authorize(random)
	require.True(t, ok)
	require.Equal(t, other.ID, got)
	b.send(t, "POST", path+"/reset", `{"token":"Next_123"}`, 200)
	_, ok = c.Authorize("Next_123")
	require.False(t, ok)
	b.send(t, "PATCH", path, `{"enabled":true}`, 200)
	_, ok = c.Authorize(token)
	require.False(t, ok)
	for _, endpoint := range []string{"users", "audit"} {
		w := b.send(t, "GET", endpoint, "", 200)
		require.NotContains(t, w.Body.String(), token)
		require.NotContains(t, w.Body.String(), "Next_123")
	}
	require.NoError(t, c.Close())
	data, err := os.ReadFile(filepath.Join(dir, "console.db"))
	require.NoError(t, err)
	for _, secret := range []string{token, "Next_123", random} {
		require.False(t, bytes.Contains(data, []byte(secret)))
	}
	c, err = Open(dir, testURL, Credentials{Password: "new admin password"})
	require.NoError(t, err)
	defer c.Close()
	b = login(t, c, "new admin password")
	require.Contains(t, b.send(t, "POST", reveal, "{}", 200).Body.String(), testURL+"/Next_123")
	require.Contains(t, b.send(t, "POST", "users/"+other.ID+"/reveal", "{}", 200).Body.String(), random)
	_, next := b.issue(t, path+"/reset", `{"token":""}`)
	_, ok = c.Authorize("Next_123")
	require.False(t, ok)
	got, ok = c.Authorize(next)
	require.True(t, ok)
	require.Equal(t, id, got)
}

func TestUnavailableTokenKey(t *testing.T) {
	c, dir := setup(t)
	u, token := login(t, c, testPassword).issue(t, "users", `{"name":"Alice"}`)
	require.NoError(t, c.Close())
	keyPath := filepath.Join(dir, tokenKeyFile)
	key, err := os.ReadFile(keyPath)
	require.NoError(t, err)
	require.NoError(t, os.Remove(keyPath))
	for _, wrong := range [][]byte{nil, bytes.Repeat([]byte{1}, 32)} {
		if wrong != nil {
			require.NoError(t, os.WriteFile(keyPath, wrong, 0600))
		}
		c, err = Open(dir, testURL, Credentials{Password: testPassword})
		require.NoError(t, err)
		got, ok := c.Authorize(token)
		require.True(t, ok)
		require.Equal(t, u.ID, got)
		b := login(t, c, testPassword)
		for _, op := range []string{"reveal", "reset"} {
			b.send(t, "POST", "users/"+u.ID+"/"+op, "{}", 503)
		}
		require.NoError(t, c.Close())
		if wrong == nil {
			require.NoFileExists(t, keyPath)
		}
	}
	require.NoError(t, os.WriteFile(keyPath, key, 0600))
	c, err = Open(dir, testURL, Credentials{Password: testPassword})
	require.NoError(t, err)
	defer c.Close()
	_, got := login(t, c, testPassword).issue(t, "users/"+u.ID+"/reveal", "{}")
	require.Equal(t, token, got)
}
