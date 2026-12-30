package coremain

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go/http3"
	"github.com/stretchr/testify/require"

	"github.com/pmkol/mosdns-x/pkg/console"
	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/utils"
)

func TestEmptyConsoleFailsClosed(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.yaml")
	const legacy = "servers:\n  - exec: main\n    listeners:\n      - protocol: udp\n        addr: 127.0.0.1:53\n"
	require.NoError(t, os.WriteFile(main, []byte(legacy), 0600))
	cfg, _, err := loadConfig(main)
	require.NoError(t, err)
	require.Nil(t, cfg.Console)

	for _, section := range []string{"console:", "console: null", "console: ~", "CONSOLE: null", "console: {}", "console:\n  public_url:"} {
		t.Run(section, func(t *testing.T) {
			require.NoError(t, os.WriteFile(main, []byte(legacy+section+"\n"), 0600))
			_, _, err := loadConfig(main)
			require.ErrorContains(t, err, "console")
		})
	}
	for _, body := range []string{`{"console":null}`, `{"console":{}}`} {
		sub := filepath.Join(dir, "extra.json")
		require.NoError(t, os.WriteFile(sub, []byte(body), 0600))
		cfg.Include = []string{sub}
		require.ErrorContains(t, mergeInclude(cfg, 0, []string{main}), "console")
	}
}

func TestConsoleExample(t *testing.T) {
	raw, err := os.ReadFile("../docs/console.yaml")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "config.yaml")
	raw = bytes.Replace(raw, []byte("password_hash: ''"), []byte("password: 'test-console-secret'"), 1)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	cfg, _, err := loadConfig(path)
	require.NoError(t, err)
	require.Len(t, cfg.Servers, 1)
	require.Empty(t, cfg.Servers[0].Name, "the v1.2.3 image rejects servers[].name")
	_, err = validateConsole(cfg)
	require.NoError(t, err)
}

func TestStrictConfig(t *testing.T) {
	dir := t.TempDir()
	main, sub := filepath.Join(dir, "main.yaml"), filepath.Join(dir, "extra.yaml")
	require.NoError(t, os.WriteFile(main, []byte("console:\n  public_url: https://dns.example.com\ninclude: ["+sub+"]\n"), 0600))
	require.NoError(t, os.WriteFile(sub, []byte("servers:\n  - exec: a\n    listeners:\n      - protocol: udp\n        addr: 127.0.0.1:53\n"), 0600))
	cfg, _, err := loadConfig(main)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "console-data"), cfg.Console.DataDir)
	require.NoError(t, mergeInclude(cfg, 0, []string{main}))
	l := cfg.Servers[0].Listeners[0]
	l.Cert, l.Key = "a", "b"
	for _, proto := range []string{"udp", "", "tcp", "dot", "tls", "doq", "quic"} {
		l.Protocol = proto
		_, err = validateConsole(cfg)
		require.NoError(t, err)
	}
	for _, proto := range []string{"http", "unknown"} {
		l.Protocol = proto
		_, err = validateConsole(cfg)
		require.ErrorContains(t, err, "servers[0].listeners[0]")
	}
	for _, proto := range []string{"doh", "https", "h3", "doh3"} {
		l.Protocol = proto
		base, err := validateConsole(cfg)
		require.NoError(t, err)
		require.Equal(t, "/dns-query", base)
	}
	for _, addr := range []string{"http://test", "https://", "https://x/a//b", "https://x/../b", "https://x/?t=1", "https://u:p@x", "https://x/%2f", "https://x:99999"} {
		cfg.Console.PublicURL = addr
		_, err = validateConsole(cfg)
		require.Error(t, err, addr)
	}
	cfg.Console.PublicURL = "https://dns.example.com/a/"
	l.URLPath = "/b"
	_, err = validateConsole(cfg)
	require.Error(t, err)
	l.URLPath = "/a"
	cfg.Console.Listen = "0.0.0.0:443"
	_, err = validateConsole(cfg)
	require.Error(t, err)
	cfg.Console.Listen = "[::1]:19090"
	cfg.API.HTTP = ":9090"
	_, err = validateConsole(cfg)
	require.Error(t, err)
	cfg.Console = nil
	_, err = validateConsole(cfg)
	require.NoError(t, err)
}

func TestConsoleSeparatePorts(t *testing.T) {
	dnsListener := &ServerListenerConfig{Protocol: "doh", Addr: ":8443", Cert: "cert", Key: "key"}
	other := &ServerListenerConfig{Protocol: "h3", Addr: "[::]:8443", Cert: "cert", Key: "key"}
	cfg := &Config{
		Console: &ConsoleConfig{PublicURL: "https://dns.example.com/dns-query"},
		Servers: []ServerConfig{
			{Listeners: []*ServerListenerConfig{dnsListener}},
			{Listeners: []*ServerListenerConfig{other}},
		},
	}
	// A reverse proxy may publish a different DNS port. TCP and UDP may share one.
	_, err := validateConsole(cfg)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:9090", cfg.Console.Listen)
	for _, tc := range []struct{ protocol, addr string }{
		{"doh", ":9090"}, {"https", "localhost:09090"}, {"doh3", "[::]:9090"}, {"h3", "192.0.2.1:9090"},
	} {
		other.Protocol, other.Addr = tc.protocol, tc.addr
		_, err = validateConsole(cfg)
		require.ErrorContains(t, err, "servers[1].listeners[0].addr")
		require.ErrorContains(t, err, "console.listen")
	}
	for _, addr := range []string{":0", ":65536", "missing-port"} {
		other.Addr = addr
		_, err = validateConsole(cfg)
		require.ErrorContains(t, err, "servers[1].listeners[0].addr")
	}
	other.UnixDomainSocket, other.Addr = true, "/tmp/dns.sock"
	_, err = validateConsole(cfg)
	require.NoError(t, err)
	cfg.Console.Listen = "[::1]:443"
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "console.public_url")
	cfg.Console.Listen = "127.0.0.1:19090"
	cfg.Console.PublicURL = "https://dns.example.com:19090"
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "console.public_url")
}

type integrationResolver struct {
	*BP
	count *atomic.Int64
}

func (r *integrationResolver) Exec(_ context.Context, q *query_context.Context, _ executable_seq.ExecutableChainNode) error {
	r.count.Add(1)
	if q.ReqMeta().GetUserID() == "" {
		return fmt.Errorf("missing user ID")
	}
	msg := new(dns.Msg).SetReply(q.Q())
	if q.Q().Question[0].Name == "ok.example." && q.Trace != nil {
		q.Trace.Forwarded = true
		q.Trace.RecordUpstreams([]string{"dns.example:443", "[2001:db8::1]:53"})
	}
	if q.Q().Question[0].Name == "error.example." {
		msg.Rcode = dns.RcodeServerFailure
	}
	if q.Q().Question[0].Name == "docs.example." {
		dnsutils.RemoveMsgECS(q.Q())
		msg.Answer = []dns.RR{
			&dns.CNAME{Hdr: dns.RR_Header{Name: "docs.example.", Class: dns.ClassINET, Rrtype: dns.TypeCNAME, Ttl: 300}, Target: "edge.example."},
			&dns.A{Hdr: dns.RR_Header{Name: "edge.example.", Class: dns.ClassINET, Rrtype: dns.TypeA, Ttl: 0}, A: net.IPv4(192, 0, 2, 1)},
		}
	}
	q.Q().Question[0].Name = "rewrite.example."
	q.SetResponse(msg)
	return nil
}

func freeListener(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

func TestConsoleDoH(t *testing.T) {
	dir := t.TempDir()
	cert, err := utils.GenerateCertificate("dns.test")
	require.NoError(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	cf, kf := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	var count atomic.Int64
	const testType = "test_console_source"
	RegNewPluginFunc(testType, func(bp *BP, _ any) (Plugin, error) { return &integrationResolver{bp, &count}, nil }, nil)
	defer DelPluginType(testType)
	const pass = "integration-local-password"
	admin, addr := freeListener(t), freeListener(t)
	cfg := &Config{
		Console: &ConsoleConfig{Listen: admin, PublicURL: "https://" + addr + "/private", DataDir: filepath.Join(dir, "console-data"), Username: "admin", Password: pass},
		Plugins: []PluginConfig{{Tag: "test", Type: testType}},
		Servers: []ServerConfig{{Exec: "test", Listeners: []*ServerListenerConfig{
			{Protocol: "doh", Addr: addr, Cert: cf, Key: kf}, {Protocol: "doh3", Addr: addr, Cert: cf, Key: kf},
		}}},
	}
	cfg.Log.Level = "warn"
	cfg.Log.File = filepath.Join(dir, "test.log")
	ctx, cancel := context.WithCancel(context.Background())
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
	origin := "http://" + admin
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	require.Eventually(t, func() bool {
		resp, e := client.Get(origin + "/api/v1/session")
		if e != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusUnauthorized
	}, 5*time.Second, 20*time.Millisecond)

	var csrf string
	api := func(method, endpoint, body string, target any) {
		t.Helper()
		req, e := http.NewRequest(method, origin+"/api/v1/"+endpoint, strings.NewReader(body))
		require.NoError(t, e)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-CSRF-Token", csrf)
		resp, e := client.Do(req)
		require.NoError(t, e)
		defer resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
		if target != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(target))
		}
	}
	var session struct {
		CSRF      string
		Listeners []console.Listener
		Servers   []console.Server
	}
	api("POST", "login", `{"username":"admin","password":"`+pass+`"}`, &session)
	csrf = session.CSRF
	require.Len(t, session.Servers, 1)
	require.True(t, session.Servers[0].HasDoH)
	require.NotEmpty(t, session.Servers[0].ID)
	require.Equal(t, []console.Listener{
		{Service: "panel", Network: "tcp", Addr: admin, PanelMode: "local"},
		{Service: "dns", Network: "tcp", Addr: addr, Protocol: "DoH", ServerID: session.Servers[0].ID},
		{Service: "dns", Network: "udp", Addr: addr, Protocol: "DoH3", ServerID: session.Servers[0].ID},
	}, session.Listeners)
	type issued struct {
		User struct{ ID string }
		URL  string
	}
	var alice, bob issued
	pool := x509.NewCertPool()
	raw, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)
	pool.AddCert(raw)
	tlsCfg := &tls.Config{RootCAs: pool, ServerName: "dns.test"}
	h2 := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg.Clone(), ForceAttemptHTTP2: true}, Timeout: 3 * time.Second}
	h3 := &http.Client{Transport: &http3.Transport{TLSClientConfig: tlsCfg.Clone()}, Timeout: 3 * time.Second}
	defer h2.CloseIdleConnections()
	defer h3.Transport.(*http3.Transport).Close()
	query := func(client *http.Client, uri, name, method string, want int) bool {
		t.Helper()
		q := new(dns.Msg).SetQuestion(name, dns.TypeA)
		if name == "docs.example." {
			q.SetEdns0(1232, false)
			dnsutils.AddECS(q.IsEdns0(), dnsutils.NewEDNS0Subnet(net.ParseIP("2001:db8:2:ff::42"), 56, true), true)
		}
		wire, e := q.Pack()
		require.NoError(t, e)
		switch name {
		case "bad.":
			wire = []byte("bad")
		case "no-type.":
			wire = wire[:len(wire)-4]
		case "no-class.":
			wire = wire[:len(wire)-2]
		}
		if method == "GET" {
			uri += "?dns=" + base64.RawURLEncoding.EncodeToString(wire)
			wire = nil
		}
		req, e := http.NewRequest(method, uri, bytes.NewReader(wire))
		require.NoError(t, e)
		var reused atomic.Bool
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused.Store(i.Reused) }}))
		req.Header.Set("Accept", "application/dns-message")
		req.Header.Set("Content-Type", "application/dns-message")
		resp, e := client.Do(req)
		require.NoError(t, e)
		defer resp.Body.Close()
		b, e := io.ReadAll(resp.Body)
		require.NoError(t, e)
		require.Equal(t, want, resp.StatusCode)
		require.Contains(t, resp.Header.Get("Cache-Control"), "no-store")
		if want == 200 {
			var response dns.Msg
			require.NoError(t, response.Unpack(b))
			require.True(t, response.Response)
		}
		return reused.Load()
	}
	base := cfg.Console.PublicURL
	query(h2, base, "empty.example.", "GET", 403)
	api("POST", "users", `{"name":"张三","token":"Alice-Home_1"}`, &alice)
	require.Equal(t, base+"/Alice-Home_1", alice.URL)
	api("POST", "users", `{"name":"李四"}`, &bob)
	for _, bad := range []string{base + "/unknown", alice.URL + "/", strings.Replace(alice.URL, "/private/", "/private%2F", 1)} {
		query(h2, bad, "no.example.", "POST", 403)
	}
	query(h3, alice.URL, "bad.", "POST", 400)
	query(h2, alice.URL, "no-type.", "GET", 400)
	query(h3, alice.URL, "no-class.", "POST", 400)
	require.Zero(t, count.Load())
	var list struct{ Users []struct{ LastSeen int64 } }
	api("GET", "users", "", &list)
	require.Len(t, list.Users, 2)
	for _, u := range list.Users {
		require.Zero(t, u.LastSeen)
	}
	// Two devices use the same link over separate DoH2 and DoH3 connections.
	query(h2, alice.URL, "WWW.Example.", "GET", 200)
	query(h2, alice.URL, "docs.example.", "GET", 200)
	query(h3, alice.URL, "www.example.", "POST", 200)
	query(h2, bob.URL, "error.example.", "POST", 200)
	api("PATCH", "users/"+bob.User.ID, `{"enabled":false}`, nil)
	require.True(t, query(h2, bob.URL, "error.example.", "GET", 403), "test must reuse the same connection")
	query(h3, bob.URL, "error.example.", "POST", 403)
	old := alice.URL
	api("POST", "users/"+alice.User.ID+"/reset", `{"token":"Alice-Home_2"}`, &alice)
	require.Equal(t, base+"/Alice-Home_2", alice.URL)
	var current issued
	api("POST", "users/"+alice.User.ID+"/reveal", "{}", &current)
	require.Equal(t, alice, current)
	query(h2, old, "www.example.", "POST", 403)
	query(h3, old, "www.example.", "GET", 403)
	query(h3, alice.URL, "ok.example.", "GET", 200)
	query(h2, alice.URL, "www.example.", "POST", 200)
	require.EqualValues(t, 6, count.Load())
	var s dnsstats.Summary
	now := time.Now().Unix()
	suffix := fmt.Sprintf("?from=%d&to=%d", now-3600, now+5)
	api("GET", "summary"+suffix, "", &s)
	require.EqualValues(t, 6, s.Total)
	require.EqualValues(t, 2, s.Active)
	require.EqualValues(t, 8, s.Rejected)
	require.EqualValues(t, 3, s.Malformed)
	require.EqualValues(t, 1, s.Failed)
	require.Equal(t, dnsstats.Count{Name: "www.example", Count: 3}, s.Domains[0])
	require.Equal(t, []dnsstats.Count{{Name: "DoH2", Count: 4}, {Name: "DoH3", Count: 2}}, s.Protocols)
	require.Equal(t, []dnsstats.Count{{Name: alice.User.ID, Count: 5}, {Name: bob.User.ID, Count: 1}}, s.Users)
	var filtered dnsstats.Summary
	api("GET", "summary"+suffix+"&userId="+alice.User.ID, "", &filtered)
	require.EqualValues(t, 5, filtered.Total)
	require.EqualValues(t, 1, filtered.Active)
	require.Equal(t, []dnsstats.Count{{Name: "DoH2", Count: 3}, {Name: "DoH3", Count: 2}}, filtered.Protocols)
	var logs dnsstats.LogPage
	api("GET", "logs"+suffix+"&userId="+alice.User.ID, "", &logs)
	require.Len(t, logs.Items, 5)
	var protocols []string
	for _, item := range logs.Items {
		protocols = append(protocols, item.Protocol)
		require.Equal(t, alice.User.ID, item.UserID)
		require.NotNil(t, item.Details)
		require.Equal(t, "127.0.0.1", item.Details.ClientIP)
		if item.Domain == "ok.example" {
			require.Equal(t, "DoH3", item.Protocol)
			require.Equal(t, []string{"dns.example:443", "[2001:db8::1]:53"}, item.Details.Upstreams)
		} else {
			require.Empty(t, item.Details.Upstreams)
		}
		if item.Domain == "docs.example" {
			require.Equal(t, "DoH2", item.Protocol)
			require.Equal(t, "2001:db8:2::/56", item.Details.IncomingECS)
			require.False(t, item.Details.Forwarded)
			require.Equal(t, []dnsstats.Answer{
				{Name: "docs.example.", Type: "CNAME", Value: "edge.example.", TTL: 300},
				{Name: "edge.example.", Type: "A", Value: "192.0.2.1", TTL: 0},
			}, item.Details.Answers)
		} else {
			require.Empty(t, item.Details.IncomingECS)
		}
	}
	require.ElementsMatch(t, []string{"DoH2", "DoH2", "DoH2", "DoH3", "DoH3"}, protocols)
	var public dnsstats.ClientIPPage
	api("GET", "security/client-ips"+suffix, "", &public)
	require.Equal(t, 2, public.Total)
	for _, item := range public.Items {
		require.Zero(t, item.Addresses, "loopback clients must not count as public")
	}

	// Neither DNS transport serves the dashboard or the management API.
	for _, transport := range []*http.Client{h2, h3} {
		for _, path := range []string{"/", "/api/v1/session"} {
			resp, err := transport.Get("https://" + addr + path)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, http.StatusForbidden, resp.StatusCode)
		}
	}
	// Even a valid query sent to the management listener must not reach DNS.
	wire, err := new(dns.Msg).SetQuestion("panel.example.", dns.TypeA).Pack()
	require.NoError(t, err)
	resp, err := client.Post(origin+strings.TrimPrefix(alice.URL, "https://"+addr), "application/dns-message", bytes.NewReader(wire))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
	require.EqualValues(t, 6, count.Load())
	rawLogs, err := os.ReadFile(cfg.Log.File)
	require.NoError(t, err)
	for _, link := range []string{old, bob.URL, alice.URL} {
		require.NotContains(t, string(rawLogs), strings.TrimPrefix(link, base+"/"))
	}
}

func TestConsoleCredentialsConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.yaml")
	load := func(fields string) (*Config, error) {
		body := "console:\n  public_url: https://dns.example.com\n  " + fields + "\n"
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
		cfg, _, err := loadConfig(file)
		return cfg, err
	}
	cfg, err := load("username: admin\n  password: '001299001234'")
	require.NoError(t, err)
	require.Equal(t, "admin", cfg.Console.Username)
	require.Equal(t, "001299001234", cfg.Console.Password)
	cfg, err = load("password_hash: '$argon2id$v=19$example'")
	require.NoError(t, err)
	require.Equal(t, "$argon2id$v=19$example", cfg.Console.PasswordHash)
	for _, fields := range []string{"username: null", "username: ''", "password: ''", "password: 123456789012", "password_hash: [sensitive-value]", "password: {key: sensitive-value}"} {
		_, err := load(fields)
		require.ErrorContains(t, err, "console.")
		require.NotContains(t, err.Error(), "sensitive-value")
	}
}
