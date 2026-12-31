package coremain

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pmkol/mosdns-x/pkg/console"
	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/pmkol/mosdns-x/web"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"golang.org/x/term"
)

func loopbackPort(addr string) uint16 {
	a, err := netip.ParseAddrPort(addr)
	if err != nil || !a.Addr().IsLoopback() {
		return 0
	}
	return a.Port()
}

func (l *ServerListenerConfig) consoleNetwork() string {
	switch l.protocolName() {
	case "DoH", "HTTP", "TCP", "DoT":
		if l.UnixDomainSocket {
			return "unix"
		}
		return "tcp"
	case "DoH3", "UDP", "DoQ":
		if l.UnixDomainSocket {
			return "unixgram"
		}
		return "udp"
	default:
		return ""
	}
}

func (c *ConsoleConfig) panelPort(sockets socketPaths) (uint16, error) {
	if (c.Cert == "") != (c.Key == "") {
		return 0, errors.New("console.cert and console.key must be set together")
	}
	if c.Cert != "" || c.AllowInsecureHTTP {
		if c.ReverseProxy != nil || c.UnixDomainSocket || (c.Cert != "" && c.AllowInsecureHTTP) {
			return 0, errors.New("console: choose only one of cert/key, allow_insecure_http or reverse_proxy (uds requires reverse_proxy)")
		}
		addr := c.Listen
		if strings.HasPrefix(addr, ":") {
			addr = "0.0.0.0" + addr
		}
		ap, err := netip.ParseAddrPort(addr)
		if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
			return 0, errors.New("console.listen requires an IP and fixed port")
		}
		ip := ap.Addr().Unmap()
		if c.AllowInsecureHTTP && !ip.IsPrivate() && !ip.IsLoopback() {
			return 0, errors.New("console.listen requires a specific private or loopback IP for allow_insecure_http")
		}
		return ap.Port(), nil
	}
	if c.ReverseProxy == nil {
		port := loopbackPort(c.Listen)
		if c.UnixDomainSocket || port == 0 {
			return 0, errors.New("console.listen must be a loopback IP and port unless using cert/key, allow_insecure_http or reverse_proxy")
		}
		return port, nil
	}
	if c.ReverseProxy.ClientProtocolHeader != "" {
		return 0, errors.New("console.reverse_proxy.client_protocol_header is only valid for DNS")
	}
	if err := c.ReverseProxy.Validate(c.UnixDomainSocket, ""); err != nil {
		return 0, fmt.Errorf("console.reverse_proxy: %w", err)
	}
	if c.UnixDomainSocket {
		return 0, sockets.add("console.listen", c.Listen, true)
	}
	port, err := proxyPort(c.Listen)
	if err != nil {
		return 0, fmt.Errorf("console.listen: %w", err)
	}
	return port, nil
}

// SO_REUSEPORT distributes packets by transport, without inspecting the DNS
// protocol. Check all services together, independently of their persistent IDs.
type dnsBinding struct {
	field, network, protocol string
	ip                       netip.Addr
}

type dnsBindings map[uint16][]dnsBinding

func (bindings dnsBindings) add(field string, l *ServerListenerConfig, panelPort uint16) error {
	network := l.consoleNetwork()
	var addr netip.AddrPort
	if network == "tcp" {
		a, err := net.ResolveTCPAddr(network, l.Addr)
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		addr = a.AddrPort()
	} else {
		a, err := net.ResolveUDPAddr(network, l.Addr)
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		addr = a.AddrPort()
	}
	port := addr.Port()
	if port == 0 {
		return fmt.Errorf("%s: invalid DNS port", field)
	}
	if port == panelPort {
		return fmt.Errorf("%s must use a different port from console.listen (%d)", field, panelPort)
	}
	ip := addr.Addr().Unmap()
	// With "tcp" and "udp" a wildcard listener can cover both IP families.
	if !ip.IsValid() { // empty host, e.g. :53
		ip = netip.IPv6Unspecified()
	}
	protocol := l.protocolName()
	for _, prev := range bindings[port] {
		if prev.network != network || prev.protocol == protocol {
			continue
		}
		if ip == prev.ip || ip.IsUnspecified() || prev.ip.IsUnspecified() {
			return fmt.Errorf("%s (%s) conflicts with %s (%s) on %s port %d", field, protocol, prev.field, prev.protocol, network, port)
		}
	}
	bindings[port] = append(bindings[port], dnsBinding{field, network, protocol, ip})
	return nil
}

func (l *ServerListenerConfig) validateConsoleListener(prefix, base string, panelPort uint16, sockets socketPaths, bindings dnsBindings) error {
	if l == nil {
		return fmt.Errorf("%s: empty listener", prefix)
	}
	if proxy := l.ReverseProxy; proxy != nil {
		if l.Protocol != "http" {
			return fmt.Errorf("%s.reverse_proxy requires protocol http", prefix)
		}
		if l.Cert != "" || l.Key != "" || l.KernelTX || l.KernelRX || l.ProxyProtocol {
			return fmt.Errorf("%s.reverse_proxy cannot use cert, key, kernel TLS or proxy_protocol", prefix)
		}
		if err := proxy.Validate(l.UnixDomainSocket, l.GetUserIPFromHeader); err != nil {
			return fmt.Errorf("%s.reverse_proxy: %w", prefix, err)
		}
	} else {
		if l.Protocol == "http" {
			return fmt.Errorf("%s: HTTP DNS requires reverse_proxy", prefix)
		}
		if l.consoleNetwork() == "" {
			return fmt.Errorf("%s: unknown listener protocol %q", prefix, l.Protocol)
		}
		if l.protocolName() != "TCP" && l.protocolName() != "UDP" && (l.Cert == "" || l.Key == "") {
			return fmt.Errorf("%s: encrypted DNS requires cert and key", prefix)
		}
	}
	if l.isDoH() && base != "" && l.URLPath != "" && strings.TrimSuffix(l.URLPath, "/") != base {
		return fmt.Errorf("%s: url_path must match console.public_url", prefix)
	}
	if l.UnixDomainSocket {
		return sockets.add(prefix+".addr", l.Addr, l.ReverseProxy != nil)
	}
	if l.ReverseProxy != nil {
		if _, err := proxyPort(l.Addr); err != nil {
			return fmt.Errorf("%s.addr: %w", prefix, err)
		}
	}
	return bindings.add(prefix+".addr", l, panelPort)
}

const dnsOnly = "dns_only"

func (cfg *Config) tokenAuth() bool {
	if cfg.Mode == dnsOnly && cfg.DoHTokenAuth != nil {
		return *cfg.DoHTokenAuth
	}
	return cfg.Console != nil
}

// Check the merged configuration before starting any listener.
func validateConsole(cfg *Config) (string, error) {
	c := cfg.Console
	switch cfg.Mode {
	case dnsOnly:
		if cfg.API.HTTP != "" {
			return "", errors.New("mode dns_only conflicts with api.http: remove the management listener")
		}
		if c == nil && cfg.tokenAuth() {
			return "", errors.New("doh_token_auth requires console.data_dir and users provisioned in the Web UI")
		}
	case "":
		if cfg.DoHTokenAuth != nil {
			return "", errors.New("doh_token_auth is only valid in mode dns_only")
		}
	default:
		return "", fmt.Errorf("unknown mode %q: omit mode or use dns_only", cfg.Mode)
	}

	var panelPort uint16
	var err error
	sockets := make(socketPaths)
	if c != nil {
		if c.DataDir == "" {
			c.DataDir = "console-data"
		}
		if cfg.StateDir != "" && sameLocation(c.DataDir, cfg.StateDir) {
			return "", errors.New("state_dir and console.data_dir must be separate directories")
		}
		if cfg.Mode != dnsOnly {
			if c.Listen == "" && !c.UnixDomainSocket {
				c.Listen = "127.0.0.1:9090"
			}
			if panelPort, err = c.panelPort(sockets); err != nil {
				return "", err
			}
			if cfg.API.HTTP != "" && loopbackPort(cfg.API.HTTP) == 0 {
				return "", errors.New("console requires api.http to be disabled or bound to a loopback IP")
			}
		}
	}
	hasDoH := false
	for i, s := range cfg.Servers {
		for j, l := range s.Listeners {
			if l == nil {
				return "", fmt.Errorf("servers[%d].listeners[%d]: empty listener", i, j)
			}
			if cfg.Mode != dnsOnly && c == nil && l.ReverseProxy != nil {
				return "", fmt.Errorf("servers[%d].listeners[%d].reverse_proxy requires console or mode dns_only", i, j)
			}
			hasDoH = hasDoH || l.isDoH()
		}
	}
	if cfg.Mode != dnsOnly && c == nil {
		return "", nil // preserve existing standalone DNS behavior
	}
	base := ""
	if c != nil && ((hasDoH && cfg.tokenAuth()) || c.PublicURL != "") {
		base, err = c.validatePublicURL(panelPort)
		if err != nil {
			return "", err
		}
	}
	bindings := make(dnsBindings)
	for i, s := range cfg.Servers {
		for j, l := range s.Listeners {
			prefix := fmt.Sprintf("servers[%d].listeners[%d]", i, j)
			if err := l.validateConsoleListener(prefix, base, panelPort, sockets, bindings); err != nil {
				return "", err
			}
			if cfg.Mode == dnsOnly && l.isDoH() && base == "" && l.URLPath != "" {
				if !strings.HasPrefix(l.URLPath, "/") || path.Clean(l.URLPath) != l.URLPath || strings.ContainsAny(l.URLPath, "?#%") {
					return "", fmt.Errorf("%s: invalid url_path", prefix)
				}
			}
		}
	}
	return base, nil
}

func (c *ConsoleConfig) validatePublicURL(panelPort uint16) (string, error) {
	u, err := url.Parse(c.PublicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(c.PublicURL, "#") || u.RawPath != "" || u.EscapedPath() != u.Path || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("console.public_url must be an HTTPS base URL without credentials, query or fragment")
	}
	publicPort := uint16(443)
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", errors.New("invalid console.public_url port")
		}
		publicPort = uint16(n)
	}
	if publicPort == panelPort {
		return "", fmt.Errorf("console.public_url must use a different port from console.listen (%d)", panelPort)
	}
	base := strings.TrimSuffix(u.Path, "/")
	if base == "" {
		base = "/dns-query"
	}
	if path.Clean(base) != base || base == "/" {
		return "", errors.New("invalid console.public_url path")
	}
	u.Path = base
	c.PublicURL = u.String()
	return base, nil
}

type consoleAccess struct {
	*console.Console
	serverID string
}

func (c consoleAccess) Rejected() {
	c.Stats().Record(dnsstats.Event{ServerID: c.serverID, Time: time.Now(), Rejected: true})
}
func (c consoleAccess) Malformed() {
	c.Stats().Record(dnsstats.Event{ServerID: c.serverID, Time: time.Now(), Malformed: true})
}

func (m *Mosdns) openConsole(cfg *ConsoleConfig, servers []ServerConfig, catalog []console.Server) error {
	network := "tcp"
	if cfg.UnixDomainSocket {
		network = "unix"
	}
	mode := "local"
	var tlsConfig *tls.Config
	switch {
	case cfg.Cert != "":
		// Fail before opening any socket. ServeTLS uses this validated pair.
		pair, err := tls.LoadX509KeyPair(cfg.Cert, cfg.Key)
		if err != nil {
			return fmt.Errorf("load console.cert and console.key: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
		mode = "https"
	case cfg.AllowInsecureHTTP:
		mode = "lan"
	case cfg.ReverseProxy != nil:
		mode = "proxy"
	}
	listeners := []console.Listener{{
		Service: "panel", Network: network, Addr: cfg.Listen,
		ReverseProxy: cfg.ReverseProxy != nil, PanelMode: mode,
	}}
	for i, s := range servers {
		for _, l := range s.Listeners {
			listeners = append(listeners, console.Listener{
				Service: "dns", ServerID: catalog[i].ID, Protocol: l.protocolName(),
				Network: l.consoleNetwork(), Addr: l.Addr, ReverseProxy: l.ReverseProxy != nil,
			})
		}
	}
	c, err := console.OpenWithServers(cfg.DataDir, cfg.PublicURL, console.Credentials{
		Username: cfg.Username, Password: cfg.Password, PasswordHash: cfg.PasswordHash,
	}, catalog, listeners...)
	if err != nil {
		return err
	}
	m.console = c
	c.SetRuntimeHistory(m.history)
	var listener net.Listener
	if cfg.UnixDomainSocket {
		listener, err = reverseproxy.ListenUnix(context.Background(), cfg.Listen)
	} else {
		listener, err = net.Listen("tcp", cfg.Listen)
	}
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", c)
	mux.Handle("/", web.Handler())
	var handler http.Handler = mux
	if cfg.ReverseProxy != nil {
		handler = cfg.ReverseProxy.WrapPanel(mux)
	} else if cfg.AllowInsecureHTTP {
		handler = console.WrapLAN(listener.Addr().(*net.TCPAddr).AddrPort(), mux)
	}
	srv := &http.Server{
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	serve := srv.Serve
	if tlsConfig != nil {
		serve = func(l net.Listener) error { return srv.ServeTLS(l, "", "") }
	}
	m.logger.Info("starting web console", zap.String("addr", cfg.Listen), zap.String("mode", mode))
	m.sc.Attach(func(done func(), stop <-chan struct{}) {
		defer done()
		errs := make(chan error, 1)
		go func() { errs <- serve(listener) }()
		select {
		case err := <-errs:
			m.sc.SendCloseSignal(fmt.Errorf("web console: %w", err))
		case <-stop:
		}
		// Drain management transactions before closing either store.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			_ = srv.Close()
		}
	})
	return nil
}

func (m *Mosdns) monitorCaches() {
	stats := m.console.Stats()
	var caches []dnsstats.CacheCounters
	for _, p := range m.plugins {
		if c, ok := p.(dnsstats.CacheCounters); ok {
			caches = append(caches, c)
		}
	}
	if len(caches) == 0 {
		return
	}
	stats.RegisterCaches(caches...)
	m.sc.Attach(func(done func(), stop <-chan struct{}) {
		defer done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				stats.SampleCaches()
			case <-stop:
				stats.SampleCaches()
				return
			}
		}
	})
}

func init() {
	AddSubCmd(&cobra.Command{
		Use: "admin-password", Hidden: true, DisableFlagParsing: true, SilenceUsage: true,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("admin-password was removed: run mosdns hash-password, set console.password_hash in the main config and restart")
		},
	})

	var stdin bool
	cmd := &cobra.Command{
		Use: "hash-password", Short: "Generate an Argon2id hash for console.password_hash.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			password, err := readAdminPassword(stdin)
			if err != nil {
				return err
			}
			defer clear(password)
			hash, err := console.HashPassword(password)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), hash)
			return err
		},
	}
	cmd.Flags().BoolVar(&stdin, "password-stdin", false, "read one password from standard input instead of the terminal")
	AddSubCmd(cmd)
}

func readAdminPassword(stdin bool) ([]byte, error) {
	if stdin {
		p, err := io.ReadAll(io.LimitReader(os.Stdin, 259))
		if err != nil {
			return nil, err
		}
		p = bytes.TrimSuffix(p, []byte("\n"))
		p = bytes.TrimSuffix(p, []byte("\r"))
		if !utf8.Valid(p) || bytes.ContainsAny(p, "\r\n") {
			return nil, errors.New("expected one UTF-8 password on stdin")
		}
		return p, nil
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("use a terminal or pass --password-stdin")
	}
	fmt.Fprint(os.Stderr, "New administrator password (12–256 bytes): ")
	p, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, err
	}
	fmt.Fprint(os.Stderr, "Confirm password: ")
	confirm, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	defer clear(confirm)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(p, confirm) {
		return nil, errors.New("passwords do not match")
	}
	return p, nil
}
