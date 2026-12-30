package coremain

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/pmkol/mosdns-x/pkg/console"
	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/pmkol/mosdns-x/pkg/safe_close"
	"github.com/pmkol/mosdns-x/pkg/server"
	D "github.com/pmkol/mosdns-x/pkg/server/dns_handler"
	"github.com/pmkol/mosdns-x/pkg/upstream"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	"github.com/pmkol/mosdns-x/pkg/utils"
	"go.uber.org/zap"
)

func TestConsoleCatalog(t *testing.T) {
	dir := t.TempDir()
	main, sub := filepath.Join(dir, "main.yaml"), filepath.Join(dir, "extra.yaml")
	require.NoError(t, os.WriteFile(sub, []byte("servers: [{exec: main, name: ' 主服务 ', listeners: [{protocol: doh, addr: '[::1]:443', cert: a, key: b}, {addr: ':53'}]}]"), 0600))
	require.NoError(t, os.WriteFile(main, []byte("include: ['"+sub+"']\nconsole: {public_url: 'https://dns.example.org'}\nservers:\n  - {exec: main, listeners: [{protocol: tcp, addr: ':53'}]}\n  - {exec: main, listeners: [{protocol: tls, addr: ':853', cert: a, key: b}]}"), 0600))
	cfg, _, err := loadConfig(main)
	require.NoError(t, err)
	require.NoError(t, mergeInclude(cfg, 0, []string{main}))
	_, err = validateConsole(cfg)
	require.NoError(t, err)
	first, err := consoleServers(cfg.Servers)
	require.NoError(t, err)
	require.Equal(t, []string{"主服务", "main (1)", "main (2)"}, []string{first[0].Name, first[1].Name, first[2].Name})
	require.True(t, first[0].HasDoH)
	require.False(t, first[1].HasDoH)
	cfg.Console.PublicURL = ""
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "public_url")
	cfg.Servers[0], cfg.Servers[2] = cfg.Servers[2], cfg.Servers[0]
	cfg.Servers[0].Listeners[0].Protocol = "dot"
	cfg.Servers[2].Exec, cfg.Servers[2].Name = "other", "renamed"
	ls := cfg.Servers[2].Listeners
	ls[0], ls[1] = ls[1], ls[0]
	ls[0].Protocol = "udp"
	ls[1].Protocol, ls[1].Addr = "https", "[0:0:0:0:0:0:0:1]:0443"
	again, err := consoleServers(cfg.Servers)
	require.NoError(t, err)
	require.Equal(t, first[0].ID, again[2].ID)
	require.Equal(t, first[2].ID, again[0].ID)
	ls[0].Addr = ":5353"
	changed, err := consoleServers(cfg.Servers)
	require.NoError(t, err)
	require.NotEqual(t, first[0].ID, changed[2].ID)
	cfg.Servers[2].Listeners = cfg.Servers[0].Listeners
	_, err = consoleServers(cfg.Servers)
	require.ErrorContains(t, err, "servers[0] and servers[2]")
	cfg.Servers = cfg.Servers[:2]
	base, err := validateConsole(cfg)
	require.NoError(t, err)
	require.Empty(t, base)
}

func TestConsoleListenerConflicts(t *testing.T) {
	listener := func(protocol, addr string) *ServerListenerConfig {
		if protocol == "http" {
			return &ServerListenerConfig{Protocol: protocol, Addr: addr, ReverseProxy: &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}}}
		}
		return &ServerListenerConfig{Protocol: protocol, Addr: addr, Cert: "cert", Key: "key"}
	}
	for _, tt := range []struct {
		first, addr, second, other string
		conflict                   bool
	}{
		{"tcp", "127.0.0.1:8443", "doh", "127.0.0.1:8443", true},
		{"dot", "[::1]:853", "https", "[0:0:0:0:0:0:0:1]:0853", true},
		{"tls", "127.0.0.1:853", "tcp", "[::ffff:127.0.0.1]:853", true},
		{"http", "127.0.0.1:8080", "tcp", ":8080", true},
		{"", ":53", "quic", "127.0.0.1:53", true},
		{"doq", "0.0.0.0:443", "h3", "127.0.0.1:443", true},
		{"udp", "[::1]:443", "doh3", "[::]:443", true},
		{"tcp", ":53", "udp", ":53", false},
		{"doh", ":443", "doh3", ":443", false},
		{"dot", ":853", "doq", ":853", false},
		{"tcp", "127.0.0.1:443", "doh", "127.0.0.2:443", false},
		{"udp", ":53", "doq", ":853", false},
		{"doh", ":443", "https", ":443", false},
	} {
		t.Run(tt.first+"+"+tt.second, func(t *testing.T) {
			a, b := listener(tt.first, tt.addr), listener(tt.second, tt.other)
			for _, servers := range [][]ServerConfig{
				{{Listeners: []*ServerListenerConfig{a, b}}},
				{{Listeners: []*ServerListenerConfig{b}}, {Listeners: []*ServerListenerConfig{a}}},
			} {
				cfg := &Config{Console: &ConsoleConfig{PublicURL: "https://dns.test"}, Servers: servers}
				_, err := validateConsole(cfg)
				if !tt.conflict {
					require.NoError(t, err)
					continue
				}
				require.ErrorContains(t, err, "servers[0].listeners[0].addr")
				if len(servers) == 1 {
					require.ErrorContains(t, err, "servers[0].listeners[1].addr")
				} else {
					require.ErrorContains(t, err, "servers[1].listeners[0].addr")
				}
			}
		})
	}
}

type ordinaryResolver struct {
	reply func(*query_context.Context, *dns.Msg)
}

func (r *ordinaryResolver) Exec(_ context.Context, q *query_context.Context, _ executable_seq.ExecutableChainNode) error {
	response := new(dns.Msg).SetReply(q.Q())
	if r.reply != nil {
		r.reply(q, response)
	}
	q.SetResponse(response)
	return nil
}

func TestConsoleUDPAnswers(t *testing.T) {
	panel, err := console.Open(t.TempDir(), "", console.Credentials{Password: "test-local-console"})
	require.NoError(t, err)
	defer panel.Close()
	entry, err := D.NewEntryHandler(D.EntryHandlerOpts{Entry: &ordinaryResolver{reply: func(q *query_context.Context, r *dns.Msg) {
		// Simulate the bufsize plugin reducing the maximum during resolution.
		if q.Q().Question[0].Name == "capped.test." {
			q.Q().IsEdns0().SetUDPSize(512)
		}
		for i := range 50 {
			r.Answer = append(r.Answer, &dns.A{
				Hdr: dns.RR_Header{Name: r.Question[0].Name, Class: dns.ClassINET, Rrtype: dns.TypeA, Ttl: uint32(60 + i)},
				A:   net.IPv4(192, 0, 2, byte(i+1)),
			})
		}
	}}})
	require.NoError(t, err)
	h := lifecycleHandler{m: &Mosdns{console: panel}, handler: entry, serverID: "lan", protocol: "UDP"}
	s := server.NewServer(server.ServerOpts{DNSHandler: h})
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- s.ServeUDP(conn) }()
	defer func() {
		s.Close()
		require.ErrorIs(t, <-done, server.ErrServerClosed)
	}()
	for _, tt := range []struct {
		name      string
		size      uint16
		truncated bool
	}{
		{"small.test.", 0, true},
		{"medium.test.", 640, true},
		{"large.test.", 1232, false},
		{"capped.test.", 1232, true},
	} {
		q := new(dns.Msg).SetQuestion(tt.name, dns.TypeA)
		if tt.size != 0 {
			q.SetEdns0(tt.size, false)
		}
		client := &dns.Client{Net: "udp", UDPSize: 1232}
		got, _, err := client.ExchangeContext(t.Context(), q, conn.LocalAddr().String())
		require.NoError(t, err)
		require.Equal(t, tt.truncated, got.Truncated)
		require.NotEmpty(t, got.Answer)
		if tt.truncated {
			require.Less(t, len(got.Answer), 50)
		} else {
			require.Len(t, got.Answer, 50)
		}
		logs, err := panel.Stats().Logs(time.Now().Add(-time.Minute), time.Now().Add(time.Minute), "", "="+tt.name, "", "", "", 10)
		require.NoError(t, err)
		require.Len(t, logs.Items, 1)
		require.NotNil(t, logs.Items[0].Details)
		require.Equal(t, logAnswers(got.Answer), logs.Items[0].Details.Answers)
	}
}

func TestConsoleInFlightLoggingChange(t *testing.T) {
	panel, err := console.Open(t.TempDir(), "", console.Credentials{Password: "test-local-console"})
	require.NoError(t, err)
	defer panel.Close()
	stats := panel.Stats()
	setLogging := func(enabled bool) {
		require.NoError(t, stats.UpdateSettings(dnsstats.Settings{LogEnabled: enabled, LogDays: 7, StatsDays: 30}, nil))
	}
	meta := query_context.NewRequestMeta(netip.MustParseAddr("192.0.2.10"))
	for _, tt := range []struct{ start, finish bool }{{false, true}, {true, false}, {true, true}} {
		setLogging(tt.start)
		entry, err := D.NewEntryHandler(D.EntryHandlerOpts{Entry: &ordinaryResolver{reply: func(q *query_context.Context, _ *dns.Msg) {
			require.Equal(t, tt.start, q.Trace != nil)
			setLogging(tt.finish)
		}}})
		require.NoError(t, err)
		h := lifecycleHandler{m: &Mosdns{console: panel}, handler: entry, serverID: "lan", protocol: "TCP"}
		_, err = h.ServeDNS(t.Context(), new(dns.Msg).SetQuestion("toggle.test.", dns.TypeA), meta)
		require.NoError(t, err)
	}
	from, to := time.Now().Add(-time.Minute), time.Now().Add(time.Minute)
	summary, err := stats.Summary(from, to, "", "")
	require.NoError(t, err)
	require.EqualValues(t, 3, summary.Total)
	logs, err := stats.Logs(from, to, "", "", "", "", "", 10)
	require.NoError(t, err)
	require.Len(t, logs.Items, 1)
	require.NotNil(t, logs.Items[0].Details)
	require.Equal(t, "192.0.2.10", logs.Items[0].Details.ClientIP)
	ips, err := stats.NonDoHRemoteIPs(t.Context(), from, to, "lan", 1)
	require.NoError(t, err)
	require.Equal(t, []dnsstats.ClientIPRow{{ServerID: "lan", IP: "192.0.2.10", Requests: 1}}, ips.Items)
}

func TestLogAAAAAnswers(t *testing.T) {
	for _, addr := range []string{"2001:db8::1", "::ffff:192.0.2.128"} {
		rr := &dns.AAAA{Hdr: dns.RR_Header{Rrtype: dns.TypeAAAA}, AAAA: net.ParseIP(addr)}
		require.Equal(t, addr, logAnswers([]dns.RR{rr})[0].Value)
	}
}

// Exercise actual listeners with no public_url or user account. All four
// listeners run the same pipeline. One query must produce exactly one row.
func TestOrdinaryConsoleListeners(t *testing.T) {
	dir := t.TempDir()
	cert, err := utils.GenerateCertificate("dns.test")
	require.NoError(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	cf, kf := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	require.NoError(t, os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	roots := x509.NewCertPool()
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)
	roots.AddCert(leaf)
	panel, err := console.Open(filepath.Join(dir, "data"), "", console.Credentials{Password: "test-local-console"})
	require.NoError(t, err)
	defer panel.Close()
	m := &Mosdns{sc: safe_close.NewSafeClose(), console: panel, logger: zap.NewNop(), execs: map[string]executable_seq.Executable{"same": &ordinaryResolver{}}}
	defer func() { m.sc.Done(); m.sc.CloseWait(); m.queryWG.Wait() }()
	for _, proto := range []string{"udp", "tcp", "dot", "doq"} {
		addr := freeListener(t)
		if proto == "udp" || proto == "doq" {
			conn, err := net.ListenPacket("udp", "127.0.0.1:0")
			require.NoError(t, err)
			addr = conn.LocalAddr().String()
			require.NoError(t, conn.Close())
		}
		l := &ServerListenerConfig{Addr: addr, Protocol: proto, Cert: cf, Key: kf}
		cfg := ServerConfig{Exec: "same", Listeners: []*ServerListenerConfig{l}}
		require.NoError(t, m.startServers(&cfg, proto))
		u, err := upstream.NewUpstream(proto+"://dns.test/dns-query", &upstream.Opt{DialAddr: addr, RootCAs: roots})
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		result, err := u.ExchangeContext(ctx, new(dns.Msg).SetQuestion("same.test.", dns.TypeA))
		cancel()
		u.Close()
		require.NoError(t, err, proto)
		require.Equal(t, dns.RcodeSuccess, result.Rcode)
		rows, err := panel.Stats().LogsFor(t.Context(), time.Now().Add(-time.Minute), time.Now().Add(time.Minute), dnsstats.Scope{ServerID: proto}, "", "", "", 5)
		require.NoError(t, err)
		require.Len(t, rows.Items, 1)
		require.Empty(t, rows.Items[0].UserID)
		require.Equal(t, l.protocolName(), rows.Items[0].Protocol)
		require.Equal(t, "127.0.0.1", rows.Items[0].Details.ClientIP)
	}
}

func TestConsoleUpstreamScope(t *testing.T) {
	panel, err := console.Open(t.TempDir(), "", console.Credentials{Password: "test-local-console"})
	require.NoError(t, err)
	defer panel.Close()
	var replay *query_context.Context
	entry, err := D.NewEntryHandler(D.EntryHandlerOpts{Entry: &ordinaryResolver{reply: func(q *query_context.Context, _ *dns.Msg) {
		replay = q.CopyForReplay()
		q.Q().Question[0].Name = "rewritten.test."
		q.ReqMeta().ObserveUpstream(time.Now(), "dns:53", 10*time.Millisecond, attempt.Success)
	}}})
	require.NoError(t, err)
	h := lifecycleHandler{m: &Mosdns{console: panel}, handler: entry, serverID: "lan", protocol: "UDP"}
	meta := query_context.NewRequestMeta(netip.MustParseAddr("192.0.2.1"))
	_, err = h.ServeDNS(t.Context(), new(dns.Msg).SetQuestion("original.test.", dns.TypeA), meta)
	require.NoError(t, err)
	require.Nil(t, meta.ObserveUpstream)
	replay.ReqMeta().ObserveUpstream(time.Now(), "dns:53", time.Second, attempt.Failure)
	s, err := panel.Stats().SummaryFor(t.Context(), time.Now().Add(-time.Minute), time.Time{}, dnsstats.Scope{ServerID: "lan", Domain: "=original.test"})
	require.NoError(t, err)
	require.EqualValues(t, 1, s.Total)
	require.Equal(t, []dnsstats.UpstreamRow{{Name: "dns:53", Count: 2, Success: 1, Failed: 1, AvgMs: 10}}, s.Upstreams)
}
