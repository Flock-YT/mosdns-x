package coremain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/pmkol/mosdns-x/pkg/runtimehistory"
	"github.com/stretchr/testify/require"
)

func TestDNSOnlyConfig(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "config.yaml")
	read := func(body string) (*Config, error) {
		t.Helper()
		require.NoError(t, os.WriteFile(main, []byte(body), 0600))
		cfg, _, err := loadConfig(main)
		if err == nil {
			_, err = validateConsole(cfg)
		}
		return cfg, err
	}
	cfg, err := read("mode: dns_only\n")
	require.NoError(t, err)
	require.False(t, cfg.tokenAuth())
	require.Equal(t, filepath.Join(dir, "runtime-data"), cfg.StateDir)
	cfg, err = read("mode: dns_only\nstate_dir: var/data\nconsole:\n  data_dir: ./ui\ndoh_token_auth: false\n")
	require.NoError(t, err)
	require.False(t, cfg.tokenAuth())
	require.Equal(t, filepath.Join(dir, "var/data"), cfg.StateDir)
	require.Equal(t, filepath.Join(dir, "ui"), cfg.Console.DataDir)
	for _, invalid := range []string{
		"mode: dnsonly", "mode: null", "mode: {}", "mode: false",
		"mode: dns_only\napi: {http: '127.0.0.1:8090'}",
		"mode: dns_only\ndoh_token_auth: true", "doh_token_auth: false",
		"mode: dns_only\ndoh_token_auth: 'false'", "mode: dns_only\ndoh_token_auth: null",
		"mode: dns_only\nstate_dir: 12",
		"mode: dns_only\nstate_dir: same\nconsole: {data_dir: ./same}",
	} {
		_, err = read(invalid)
		require.Error(t, err, invalid)
	}
	cfg, err = read("mode: dns_only\nconsole: {data_dir: ./ui}")
	require.NoError(t, err)
	require.True(t, cfg.tokenAuth())
	require.ErrorContains(t, runMosdns(t.Context(), cfg), "console.db")
	require.NoDirExists(t, cfg.Console.DataDir)
	require.NoError(t, os.Mkdir(cfg.Console.DataDir, 0700))
	db := filepath.Join(cfg.Console.DataDir, "console.db")
	require.NoError(t, os.WriteFile(db, []byte("invalid"), 0600))
	require.Error(t, runMosdns(t.Context(), cfg))
	content, err := os.ReadFile(db)
	require.NoError(t, err)
	require.Equal(t, "invalid", string(content))
}

func TestIndependentRuntimeSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	require.NoError(t, os.WriteFile(path, []byte("mode: dns_only\nstate_dir: .\n"), 0600))
	_, _, err := loadConfig(path)
	require.ErrorContains(t, err, "separate files")
	for _, body := range []string{"mode: dns_only", "state_dir: ./state", "doh_token_auth: false"} {
		sub := filepath.Join(dir, "fragment.yaml")
		require.NoError(t, os.WriteFile(sub, []byte(body), 0600))
		cfg := &Config{Include: []string{sub}, StateDir: dir}
		require.ErrorContains(t, mergeInclude(cfg, 0, nil), "main file")
	}
	cfg, _, err := loadConfig("../docs/dns-only.yaml")
	require.NoError(t, err)
	_, err = validateConsole(cfg)
	require.NoError(t, err)
	require.Nil(t, cfg.Console)
	require.Equal(t, dnsOnly, cfg.Mode)
}

type modeResolver struct{ *BP }

func (r *modeResolver) Exec(_ context.Context, q *query_context.Context, _ executable_seq.ExecutableChainNode) error {
	reply := new(dns.Msg).SetReply(q.Q())
	if q.Q().Question[0].Name == "error.example." {
		reply.Rcode = dns.RcodeServerFailure
	}
	q.SetResponse(reply)
	return nil
}

// Stop each instance before the next one opens the same management, statistics
// and runtime directories. Exercise real TCP listeners and authenticated writes.
func TestDNSOnlyRoundTrip(t *testing.T) {
	const kind = "test_mode_roundtrip"
	RegNewPluginFunc(kind, func(bp *BP, _ any) (Plugin, error) { return &modeResolver{bp}, nil }, nil)
	defer DelPluginType(kind)
	dir := t.TempDir()
	addr, admin := freeListener(t), freeListener(t)
	for addr == admin {
		admin = freeListener(t)
	}
	c := &ConsoleConfig{Listen: admin, PublicURL: "https://dns.test/private", DataDir: filepath.Join(dir, "console"), Password: "test-mode-admin-password"}
	cfg := &Config{
		Mode: dnsOnly, StateDir: filepath.Join(dir, "runtime-data"),
		Plugins: []PluginConfig{{Tag: "test", Type: kind}},
		Servers: []ServerConfig{{Exec: "test", Listeners: []*ServerListenerConfig{{
			Protocol: "http", Addr: addr, GetUserIPFromHeader: "X-Real-IP",
			ReverseProxy: &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}},
		}}}},
	}
	cfg.Log.Level = "error"
	run := func(fn func()) {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- runMosdns(ctx, cfg) }()
		defer func() {
			cancel()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("shutdown timed out")
			}
		}()
		require.Eventually(t, func() bool {
			conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
			if err != nil {
				return false
			}
			conn.Close()
			return true
		}, 5*time.Second, 20*time.Millisecond)
		if cfg.Mode == dnsOnly {
			conn, err := net.DialTimeout("tcp", admin, 200*time.Millisecond)
			if conn != nil {
				conn.Close()
			}
			require.Error(t, err, "management port is listening")
		}
		fn()
	}
	origin := "http://" + admin
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client.Jar = jar
	var session struct{ CSRF string }
	api := func(method, endpoint, body string, out any) {
		t.Helper()
		req, err := http.NewRequest(method, origin+"/api/v1/"+endpoint, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-CSRF-Token", session.CSRF)
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode, endpoint)
		if out != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
	}
	login := func() {
		session.CSRF = ""
		api("POST", "login", `{"username":"root","password":"test-mode-admin-password"}`, &session)
	}
	query := func(path, proto, ip, name string, status int) {
		t.Helper()
		wire, err := new(dns.Msg).SetQuestion(name, dns.TypeA).Pack()
		require.NoError(t, err)
		req, err := http.NewRequest("POST", "http://"+addr+path, bytes.NewReader(wire))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/dns-message")
		req.Header.Set("X-Forwarded-Proto", proto)
		req.Header.Set("X-Real-IP", ip)
		resp, err := client.Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, status, resp.StatusCode, path)
	}
	const ip = "192.0.2.42"
	run(func() {
		query("/dns-query", "https", ip, "ok.example.", 200)
		query("/dns-query", "http", ip, "ok.example.", 403)
		query("/dns-query", "https", "bad", "ok.example.", 403)
		query("/api/v1/session", "https", ip, "ok.example.", 403)
		require.NoDirExists(t, c.DataDir)
	})
	cfg.Mode, cfg.Console = "", c
	var user struct{ User struct{ ID string } }
	run(func() {
		login()
		api("POST", "users", `{"name":"A","token":"mode-token-one"}`, &user)
		var b struct{ User struct{ ID string } }
		api("POST", "users", `{"name":"B","token":"mode-token-two"}`, &b)
		api("PATCH", "users/"+b.User.ID, `{"enabled":false}`, nil)
		var status runtimehistory.Status
		api("GET", "settings/runtime-logs", "", &status)
		api("PUT", "settings/runtime-logs", fmt.Sprintf(`{"enabled":true,"retentionDays":14,"maxSizeMiB":64,"version":%q}`, status.Version), nil)
	})
	settings, err := os.ReadFile(filepath.Join(cfg.StateDir, "settings.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(settings), "retention_days: 14")
	cfg.Mode = dnsOnly
	// The DNS process needs neither a panel password nor the link decryption key.
	c.Password = ""
	key := filepath.Join(c.DataDir, "token.key")
	require.NoError(t, os.Rename(key, key+".backup"))
	run(func() {
		query("/private/mode-token-one", "https", ip, "ok.example.", 200)
		query("/private/mode-token-two", "https", ip, "ok.example.", 403)
		query("/private", "https", ip, "ok.example.", 403)
		query("/private/mode-token-one", "http", ip, "ok.example.", 403)
		require.NoFileExists(t, key)
	})
	require.NoError(t, os.Rename(key+".backup", key))
	cfg.Mode, c.Password = "", "test-mode-admin-password"
	var before int
	run(func() {
		login()
		api("PUT", "settings", `{"logDays":7,"statsDays":30,"logEnabled":false}`, nil)
		api("POST", "users/"+user.User.ID+"/reset", `{"token":"mode-token-new"}`, nil)
		var page runtimehistory.Page
		api("GET", "runtime-logs?q=starting%20server", "", &page)
		before = len(page.Items)
		require.Equal(t, 4, before)
	})
	cfg.Mode = dnsOnly
	run(func() {
		query("/private/mode-token-one", "https", ip, "ok.example.", 403)
		query("/private/mode-token-new", "https", ip, "error.example.", 200)
	})
	off := false
	cfg.DoHTokenAuth = &off
	run(func() {
		query("/private", "https", ip, "anon.example.", 200)
		query("/private/mode-token-new", "https", ip, "ok.example.", 403)
		query("/private", "https", "", "ok.example.", 403)
	})
	cfg.Mode, cfg.DoHTokenAuth = "", nil
	run(func() {
		login()
		params := fmt.Sprintf("?from=%d&to=%d", time.Now().Unix()-3600, time.Now().Unix()+60)
		var summary dnsstats.Summary
		api("GET", "summary"+params, "", &summary)
		require.EqualValues(t, 3, summary.Total)
		require.EqualValues(t, 1, summary.Failed)
		require.EqualValues(t, 6, summary.Rejected)
		require.Equal(t, []dnsstats.Count{{Name: user.User.ID, Count: 2}}, summary.Users)
		var logs dnsstats.LogPage
		api("GET", "logs"+params, "", &logs)
		require.Len(t, logs.Items, 1)
		require.Equal(t, ip, logs.Items[0].Details.ClientIP)
		require.Equal(t, user.User.ID, logs.Items[0].UserID)
		var users struct {
			Users []struct {
				ID       string
				LastSeen int64
			}
		}
		api("GET", "users", "", &users)
		require.Len(t, users.Users, 2)
		for _, u := range users.Users {
			require.Equal(t, u.ID == user.User.ID, u.LastSeen > 0)
		}
		var page runtimehistory.Page
		api("GET", "runtime-logs?q=starting%20server", "", &page)
		require.Len(t, page.Items, before+3)
		require.Equal(t, 14, page.Status.Active.RetentionDays)
	})
}
