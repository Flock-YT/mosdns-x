package console

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLANAccess(t *testing.T) {
	const addr = "192.168.1.1:9090"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tc := range []struct {
		bind, host, peer string
		status           int
	}{
		{addr, addr, "10.0.0.1:1234", 204},
		{addr, addr, "[::ffff:172.16.1.2]:1234", 204},
		{addr, addr, "[::ffff:203.0.113.2]:1234", 403},
		{addr, addr, "invalid", 403},
		{addr, addr, "203.0.113.2:1234", 403},
		{addr, "rebind.example:9090", "192.168.1.2:1234", 403},
		{addr, "192.168.1.1", "192.168.1.2:1234", 403},
		{addr, "127.0.0.1:9090", "127.0.0.1:1234", 403},
		{"[fd00::1]:80", "[fd00::1]", "[fd00::2]:1234", 204},
		{"[fd00::1]:80", "[fd00::1]:80", "[::1]:1234", 204},
		{"[fd00::1]:80", "[fd00::1]", "[2001:db8::1]:1234", 403},
	} {
		h := WrapLAN(netip.MustParseAddrPort(tc.bind), next)
		for _, path := range []string{"/", "/assets/site.js", "/api/v1/session"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Host, req.RemoteAddr = tc.host, tc.peer
			req.Header.Set("X-Real-IP", "192.168.1.2")
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			req.Header.Set("X-Forwarded-Proto", "https")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, "%+v %s", tc, path)
		}
	}
}

func TestLANSession(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	const host = "192.168.1.1:9090"
	b := browser{handler: WrapLAN(netip.MustParseAddrPort(host), c), origin: "http://" + host}
	fromLAN := func(r *http.Request) {
		r.RemoteAddr = "192.168.1.2:1234"
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	const loginBody = `{"username":"root","password":"test console password"}`
	b.send(t, "POST", "login", loginBody, 403, fromLAN, func(r *http.Request) { r.Header.Set("Origin", "https://"+host) })
	w := b.send(t, "POST", "login", loginBody, 200, fromLAN)
	b.cookie = w.Result().Cookies()[0]
	require.False(t, b.cookie.Secure)
	require.True(t, b.cookie.HttpOnly)
	require.Equal(t, http.SameSiteStrictMode, b.cookie.SameSite)
	b.send(t, "GET", "session", "", 200, fromLAN, func(r *http.Request) { r.RemoteAddr = "127.0.0.1:1234" })
	b.send(t, "POST", "logout", "{}", 403, fromLAN)
	var session struct{ CSRF string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &session))
	b.csrf = session.CSRF
	b.send(t, "POST", "logout", "{}", 200, fromLAN)
	b.send(t, "GET", "session", "", 401, fromLAN)
}
