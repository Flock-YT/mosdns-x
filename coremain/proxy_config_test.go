package coremain

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/stretchr/testify/require"
)

func TestProxyConfigInput(t *testing.T) {
	main := filepath.Join(t.TempDir(), "config.yaml")
	for _, raw := range []string{
		"null", "{}", "[]", "false", "{unknown: null}", "{trusted_proxies: []}", "{trusted_proxies: null}",
		"{trusted_proxies: '127.0.0.1'}", "{trusted_proxies: [true]}", "{trusted_proxies: ['']}",
		"{trust_unix_socket: 'true'}", "{trust_unix_socket: 1}",
		"{trusted_proxies: ['127.0.0.1'], client_protocol_header: 42}",
	} {
		t.Run(raw, func(t *testing.T) {
			for _, template := range []string{
				"console:\n  public_url: https://dns.test\n  reverse_proxy: %s\n",
				"servers:\n  - listeners:\n      - protocol: http\n        reverse_proxy: %s\n",
			} {
				require.NoError(t, os.WriteFile(main, []byte(fmt.Sprintf(template, raw)), 0600))
				_, _, err := loadConfig(main)
				require.ErrorContains(t, err, "reverse_proxy")
			}
		})
	}
	for _, raw := range []string{
		"console:\n  uds: 'false'",
		"servers: [{listeners: [{reverse_proxy: {trust_unix_socket: true}, uds: 1}]}]",
		"servers: [{listeners: [{reverse_proxy: {trust_unix_socket: true}, get_user_ip_from_header: 1}]}]",
	} {
		require.NoError(t, os.WriteFile(main, []byte(raw), 0600))
		_, _, err := loadConfig(main)
		require.Error(t, err)
	}
}

func TestProxyWithIncludedListener(t *testing.T) {
	dir := t.TempDir()
	main, sub := filepath.Join(dir, "main.yaml"), filepath.Join(dir, "dns.yaml")
	require.NoError(t, os.WriteFile(main, []byte(`console:
  public_url: https://dns.test
  listen: ":9090"
  reverse_proxy:
    trusted_proxies: ["172.24.0.2"]
include:
  - `+sub+"\n"), 0600))
	require.NoError(t, os.WriteFile(sub, []byte(`servers:
  - exec: test
    listeners:
      - protocol: http
        addr: "[::]:8080"
        get_user_ip_from_header: X-Real-IP
        reverse_proxy:
          trusted_proxies: ["172.24.0.3", "fd00:1234::/64"]
          client_protocol_header: X-Client-HTTP-Version
      - protocol: doh3
        addr: ":8443"
        cert: cert.pem
        key: key.pem
`), 0600))
	cfg, _, err := loadConfig(main)
	require.NoError(t, err)
	require.NoError(t, mergeInclude(cfg, 0, []string{main}))
	base, err := validateConsole(cfg)
	require.NoError(t, err)
	require.Equal(t, "/dns-query", base)
	require.Equal(t, []string{"172.24.0.2"}, cfg.Console.ReverseProxy.TrustedProxies)
	listeners := cfg.Servers[0].Listeners
	require.Equal(t, "tcp", listeners[0].consoleNetwork())
	require.Equal(t, []string{"172.24.0.3", "fd00:1234::/64"}, listeners[0].ReverseProxy.TrustedProxies)
	require.Equal(t, "X-Client-HTTP-Version", listeners[0].ReverseProxy.ClientProtocolHeader)
	require.Equal(t, "X-Real-IP", listeners[0].GetUserIPFromHeader)
	require.Nil(t, listeners[1].ReverseProxy)
	cfg.Console = nil
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "servers[0].listeners[0].reverse_proxy requires console")
}

func TestProxyListenerConfig(t *testing.T) {
	tcp := func() *reverseproxy.Config {
		return &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}}
	}
	for _, tc := range []struct {
		name   string
		change func(*ConsoleConfig, *ServerListenerConfig)
		want   string
	}{
		{"both", func(c *ConsoleConfig, l *ServerListenerConfig) {}, ""},
		{"panel only", func(c *ConsoleConfig, l *ServerListenerConfig) {
			l.Protocol, l.Cert, l.Key, l.ReverseProxy = "doh", "cert", "key", nil
		}, ""},
		{"DNS only", func(c *ConsoleConfig, l *ServerListenerConfig) {
			c.Listen, c.ReverseProxy = "127.0.0.1:9090", nil
		}, ""},
		{"panel off", func(c *ConsoleConfig, l *ServerListenerConfig) { c.ReverseProxy = nil }, "console.listen"},
		{"DNS off", func(c *ConsoleConfig, l *ServerListenerConfig) { l.ReverseProxy = nil }, "requires reverse_proxy"},
		{"scheme", func(c *ConsoleConfig, l *ServerListenerConfig) { c.PublicURL = "http://dns.test" }, "public_url"},
		{"port collision", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Addr = ":9090" }, "console.listen"},
		{"public port", func(c *ConsoleConfig, l *ServerListenerConfig) { c.Listen = ":443" }, "public_url"},
		{"public address", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Addr = "8.8.8.8:8080" }, ".addr"},
		{"inconsistent path", func(c *ConsoleConfig, l *ServerListenerConfig) { l.URLPath = "/public" }, "url_path"},
		{"panel protocol header", func(c *ConsoleConfig, l *ServerListenerConfig) {
			c.ReverseProxy.ClientProtocolHeader = "X-Version"
		}, "client_protocol_header"},
		{"no trusted peer", func(c *ConsoleConfig, l *ServerListenerConfig) { l.ReverseProxy.TrustedProxies = nil }, "trusted_proxies"},
		{"PROXY protocol", func(c *ConsoleConfig, l *ServerListenerConfig) { l.ProxyProtocol = true }, "proxy_protocol"},
		{"certificate", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Cert = "cert" }, "cert"},
		{"key", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Key = "key" }, "key"},
		{"TLS protocol", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Protocol = "https" }, "protocol http"},
		{"UDP", func(c *ConsoleConfig, l *ServerListenerConfig) { l.Protocol = "udp" }, "protocol http"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ConsoleConfig{PublicURL: "https://dns.test", Listen: "0.0.0.0:9090", ReverseProxy: tcp()}
			l := &ServerListenerConfig{Protocol: "http", Addr: "172.24.0.3:8080", ReverseProxy: tcp()}
			tc.change(c, l)
			cfg := &Config{Console: c, Servers: []ServerConfig{{Listeners: []*ServerListenerConfig{l}}}}
			_, err := validateConsole(cfg)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			cfg.API.HTTP = ":9999"
			_, err = validateConsole(cfg)
			require.ErrorContains(t, err, "api.http")
		})
	}
}

func TestProxySocketPaths(t *testing.T) {
	dir := t.TempDir()
	unix := &reverseproxy.Config{TrustUnixSocket: true}
	c := &ConsoleConfig{PublicURL: "https://dns.test", Listen: filepath.Join(dir, "admin.sock"), UnixDomainSocket: true, ReverseProxy: unix}
	l := &ServerListenerConfig{Protocol: "http", Addr: filepath.Join(dir, "dns.sock"), UnixDomainSocket: true, ReverseProxy: unix}
	cfg := &Config{Console: c, Servers: []ServerConfig{{Listeners: []*ServerListenerConfig{l}}}}
	_, err := validateConsole(cfg)
	require.NoError(t, err)
	require.Equal(t, "unix", l.consoleNetwork())
	for _, addr := range []string{"", "dns.sock", "@dns", c.Listen} {
		l.Addr = addr
		_, err = validateConsole(cfg)
		require.ErrorContains(t, err, "listeners[0].addr")
	}
	l.Addr = filepath.Join(dir, "dns.sock")
	legacy := &ServerListenerConfig{Protocol: "h3", Addr: l.Addr, UnixDomainSocket: true, Cert: "cert", Key: "key"}
	cfg.Servers = append(cfg.Servers, ServerConfig{Listeners: []*ServerListenerConfig{legacy}})
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "different socket")
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	legacy.Addr = filepath.Join(alias, "admin.sock")
	_, err = validateConsole(cfg)
	require.ErrorContains(t, err, "different socket")
}
