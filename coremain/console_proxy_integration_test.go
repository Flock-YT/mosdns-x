package coremain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/require"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
)

func TestConsoleBehindReverseProxy(t *testing.T) {
	var count atomic.Int64
	const pluginType = "test_console_proxy_source"
	RegNewPluginFunc(pluginType, func(bp *BP, _ any) (Plugin, error) { return &integrationResolver{bp, &count}, nil }, nil)
	defer DelPluginType(pluginType)

	// Only the public proxy holds a certificate. Its HTTP/3 listener forwards
	// the client protocol while both backends use ordinary HTTP.
	edge := httptest.NewUnstartedServer(nil)
	defer edge.Close()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer udp.Close()
	panel := freeListener(t)
	for panel == udp.LocalAddr().String() {
		panel = freeListener(t)
	}
	resolver := freeListener(t)
	for resolver == panel {
		resolver = freeListener(t)
	}
	const clientIP = "2001:db8::123"
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.URL.Scheme, r.Out.URL.Host = "http", panel
		if strings.HasPrefix(r.In.URL.Path, "/private/") {
			r.Out.URL.Host = resolver
		}
		r.SetXForwarded()
		r.Out.Header.Set("X-Real-IP", clientIP)
		r.Out.Header.Set("X-Client-Protocol", r.In.Proto)
	}}
	edge.Config.Handler = proxy
	edge.StartTLS()
	h3 := &http3.Server{Handler: proxy, TLSConfig: edge.TLS.Clone()}
	stopped := make(chan error, 1)
	go func() { stopped <- h3.Serve(udp) }()
	defer func() {
		require.NoError(t, h3.Close())
		require.ErrorIs(t, <-stopped, http.ErrServerClosed)
	}()

	dir := t.TempDir()
	publicURL := "https://" + udp.LocalAddr().String() + "/private"
	cfg := &Config{
		Console: &ConsoleConfig{
			Listen: panel, PublicURL: publicURL, DataDir: filepath.Join(dir, "data"),
			Username: "admin", Password: "integration-local-password",
			ReverseProxy: &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}},
		},
		Plugins: []PluginConfig{{Tag: "test", Type: pluginType}},
		Servers: []ServerConfig{{Exec: "test", Listeners: []*ServerListenerConfig{{
			Protocol: "http", Addr: resolver, GetUserIPFromHeader: "X-Real-IP",
			ReverseProxy: &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}, ClientProtocolHeader: "X-Client-Protocol"},
		}}}},
	}
	cfg.Log.Level, cfg.Log.File = "warn", filepath.Join(dir, "test.log")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runMosdns(ctx, cfg) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}()
	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", resolver, time.Second)
		if err != nil {
			return false
		}
		conn.Close()
		return true
	}, 5*time.Second, 20*time.Millisecond)

	browser := edge.Client()
	browser.Timeout = 3 * time.Second
	browser.Jar, err = cookiejar.New(nil)
	require.NoError(t, err)
	var session struct{ CSRF string }
	api := func(method, endpoint, body string, out any) {
		t.Helper()
		req, err := http.NewRequest(method, edge.URL+"/api/v1/"+endpoint, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", edge.URL)
		req.Header.Set("X-CSRF-Token", session.CSRF)
		resp, err := browser.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
		if endpoint == "login" {
			require.Len(t, resp.Cookies(), 1)
			require.True(t, resp.Cookies()[0].Secure)
		}
		if out != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
	}
	api("POST", "login", `{"username":"admin","password":"integration-local-password"}`, &session)
	require.NotEmpty(t, session.CSRF)
	var issued struct {
		User struct{ ID string }
		URL  string
	}
	api("POST", "users", `{"name":"test","token":"proxy-token-1"}`, &issued)
	require.Equal(t, publicURL+"/proxy-token-1", issued.URL)

	transport := &http3.Transport{TLSClientConfig: browser.Transport.(*http.Transport).TLSClientConfig.Clone()}
	defer transport.Close()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	wire, err := new(dns.Msg).SetQuestion("ok.example.", dns.TypeA).Pack()
	require.NoError(t, err)
	query := func(want int) {
		t.Helper()
		resp, err := client.Post(issued.URL, "application/dns-message", bytes.NewReader(wire))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, want, resp.StatusCode)
		require.Equal(t, "private, no-store", resp.Header.Get("Cache-Control"))
		if want == 200 {
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			var reply dns.Msg
			require.NoError(t, reply.Unpack(body))
			require.True(t, reply.Response)
			require.Equal(t, dns.RcodeSuccess, reply.Rcode)
		}
	}
	query(200)
	api("POST", "users/"+issued.User.ID+"/reset", `{"token":"proxy-token-2"}`, nil)
	query(403)
	require.EqualValues(t, 1, count.Load())

	now := time.Now().Unix()
	period := fmt.Sprintf("?from=%d&to=%d", now-3600, now+5)
	var summary dnsstats.Summary
	api("GET", "summary"+period, "", &summary)
	require.EqualValues(t, 1, summary.Rejected)
	require.Equal(t, []dnsstats.Count{{Name: "DoH3", Count: 1}}, summary.Protocols)
	var logs dnsstats.LogPage
	api("GET", "logs"+period, "", &logs)
	require.Len(t, logs.Items, 1)
	require.Equal(t, issued.User.ID, logs.Items[0].UserID)
	require.Equal(t, "DoH3", logs.Items[0].Protocol)
	require.NotNil(t, logs.Items[0].Details)
	require.Equal(t, clientIP, logs.Items[0].Details.ClientIP)
}
