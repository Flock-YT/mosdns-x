package reverseproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrustPolicy(t *testing.T) {
	h := http.Header{}
	h.Set("X-Forwarded-Proto", "https")
	h.Set("X-Real-IP", "2001:db8::7")
	h.Set("X-Forwarded-For", "192.0.2.1")
	c := Config{TrustedProxies: []string{"192.0.2.10", "2001:db8:1::/64"}, ClientProtocolHeader: "X-Client-HTTP-Version"}
	_, ok := c.Check("192.0.2.10:1", h, "X-Real-IP")
	require.False(t, ok, "unvalidated configuration must fail closed")
	require.NoError(t, c.Validate(false, "X-Real-IP"))
	for _, peer := range []string{"192.0.2.10:1", "[::ffff:192.0.2.10]:20", "[2001:db8:1::55]:80"} {
		addr, ok := c.Check(peer, h, "X-Real-IP")
		require.True(t, ok)
		require.Equal(t, "2001:db8::7", addr.String())
	}
	for _, peer := range []string{"192.0.2.11:12", "[2001:db8::55]:80", "127.0.0.1:5555", "", "@"} {
		_, ok := c.Check(peer, h, "X-Real-IP")
		require.False(t, ok, peer)
	}
	addr, ok := c.Check("192.0.2.10:3", h, "")
	require.True(t, ok)
	require.Equal(t, "192.0.2.10", addr.String(), "unconfigured headers must be ignored")
	for _, values := range [][]string{nil, {"http"}, {"https", "https"}, {"https,http"}} {
		bad := h.Clone()
		bad["X-Forwarded-Proto"] = values
		_, ok := c.Check("192.0.2.10:1", bad, "")
		require.False(t, ok)
	}
	for _, values := range [][]string{nil, {"bad"}, {"1.2.3.4", "5.6.7.8"}, {"1.2.3.4, 5.6.7.8"}, {"fe80::42%eth0"}} {
		bad := h.Clone()
		bad[http.CanonicalHeaderKey("X-Real-IP")] = values
		_, ok := c.Check("192.0.2.10:1", bad, "X-Real-IP")
		require.False(t, ok)
	}
	c.TrustedProxies = nil
	require.Error(t, c.Validate(false, ""))
	_, ok = c.Check("192.0.2.10:1", h, "")
	require.False(t, ok)
}

func TestInvalidPolicy(t *testing.T) {
	for _, list := range [][]string{nil, {""}, {"0.0.0.0/0"}, {"::/0"}, {"0.0.0.0/1", "128.0.0.0/1"},
		{"192.0.2.25/24"}, {"::ffff:192.0.2.1/120"}, {"bad"}, {"fe80::1%en0"}, {"*"}} {
		c := Config{TrustedProxies: list}
		require.Error(t, c.Validate(false, ""), "%v", list)
	}
	c := Config{TrustedProxies: []string{"127.0.0.1"}}
	require.Error(t, c.Validate(true, ""))
	c.TrustUnixSocket = true
	require.Error(t, c.Validate(false, ""))
	require.Error(t, c.Validate(true, ""))
	c.TrustedProxies = nil
	for _, name := range []string{"X-Client-IP", "x-forwarded-proto", "Bad Header", "IP\r\n"} {
		c.ClientProtocolHeader = name
		require.Error(t, c.Validate(true, "x-client-ip"))
	}
	c.ClientProtocolHeader = ""
	require.Error(t, c.Validate(true, "X-Forwarded-Proto"))
	require.NoError(t, c.Validate(true, ""))
	addr, ok := c.Check("@", http.Header{"X-Forwarded-Proto": {"https"}}, "")
	require.True(t, ok)
	require.False(t, addr.IsValid())
}

func TestClientProtocol(t *testing.T) {
	const name = "X-Client-HTTP-Version"
	h := http.Header{}
	c := Config{ClientProtocolHeader: name}
	for _, tt := range []struct {
		values []string
		want   string
	}{
		{[]string{"HTTP/2"}, "h2"}, {[]string{"HTTP/2.0"}, "h2"},
		{[]string{"HTTP/3"}, "h3"}, {[]string{"HTTP/3.0"}, "h3"},
		{nil, ""}, {[]string{"HTTP/1.1"}, ""}, {[]string{"HTTP/2", "HTTP/3"}, ""},
		{[]string{"HTTP/2, HTTP/3"}, ""},
	} {
		h[http.CanonicalHeaderKey(name)] = tt.values
		require.Equal(t, tt.want, c.ClientProtocol(h))
	}
	c.ClientProtocolHeader = ""
	h.Set(name, "HTTP/3")
	require.Empty(t, c.ClientProtocol(h))
}

func TestPanelGate(t *testing.T) {
	c := Config{TrustedProxies: []string{"172.23.0.2"}}
	require.NoError(t, c.Validate(false, ""))
	site := c.WrapPanel(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.True(t, VerifiedHTTPS(r))
		require.Nil(t, r.TLS)
		require.Equal(t, "172.23.0.2:1234", r.RemoteAddr)
		w.WriteHeader(204)
	}))
	for _, path := range []string{"/", "/assets/index.js", "/api/v1/session"} {
		for _, tt := range []struct {
			peer, proto string
			status      int
		}{
			{"172.23.0.2:1234", "https", 204},
			{"172.23.0.2:1234", "http", 403},
			{"172.23.0.2:1234", "", 403},
			{"127.0.0.1:90", "https", 403},
			{"172.23.0.3:1234", "https", 403},
		} {
			r := httptest.NewRequest("GET", "http://localhost"+path, nil)
			r.RemoteAddr = tt.peer
			r.Header.Set("X-Forwarded-Proto", tt.proto)
			w := httptest.NewRecorder()
			site.ServeHTTP(w, r)
			require.Equal(t, tt.status, w.Code)
			require.False(t, VerifiedHTTPS(r))
		}
	}
}
