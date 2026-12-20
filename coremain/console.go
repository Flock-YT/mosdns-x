package coremain

import (
	"bytes"
	"context"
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
	"github.com/pmkol/mosdns-x/web"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"golang.org/x/term"
)

func loopback(addr string) bool {
	a, err := netip.ParseAddrPort(addr)
	return err == nil && a.Addr().IsLoopback() && a.Port() != 0
}

// Check the merged configuration before any listener is started. There is no
// per-listener opt-out, even for a local listener or an included file.
func validateConsole(cfg *Config) (string, error) {
	c := cfg.Console
	if c == nil {
		return "", nil
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:9090"
	}
	if c.DataDir == "" {
		c.DataDir = "console-data"
	}
	if !loopback(c.Listen) {
		return "", errors.New("console.listen must be a loopback IP and port")
	}
	if cfg.API.HTTP != "" && !loopback(cfg.API.HTTP) {
		return "", errors.New("console requires api.http to be disabled or bound to a loopback IP")
	}
	u, err := url.Parse(c.PublicURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(c.PublicURL, "#") || u.RawPath != "" || u.EscapedPath() != u.Path || strings.HasSuffix(u.Host, ":") {
		return "", errors.New("console.public_url must be an HTTPS base URL without credentials, query or fragment")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errors.New("invalid console.public_url port")
		}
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
	for i, s := range cfg.Servers {
		for j, l := range s.Listeners {
			prefix := fmt.Sprintf("servers[%d].listeners[%d]", i, j)
			if l == nil {
				return "", fmt.Errorf("%s: empty listener", prefix)
			}
			switch l.Protocol {
			case "doh", "https", "doh3", "h3":
			default:
				return "", fmt.Errorf("%s: console requires DoH or DoH3, got %q", prefix, l.Protocol)
			}
			if l.URLPath != "" && strings.TrimSuffix(l.URLPath, "/") != base {
				return "", fmt.Errorf("%s: url_path must match console.public_url", prefix)
			}
			if l.Cert == "" || l.Key == "" {
				return "", fmt.Errorf("%s: console requires cert and key", prefix)
			}
		}
	}
	return base, nil
}

type consoleAccess struct{ *console.Console }

func (c consoleAccess) Rejected() { c.Stats().Record(dnsstats.Event{Time: time.Now(), Rejected: true}) }
func (c consoleAccess) Malformed() {
	c.Stats().Record(dnsstats.Event{Time: time.Now(), Malformed: true})
}

func (m *Mosdns) openConsole(cfg *ConsoleConfig) error {
	c, err := console.Open(cfg.DataDir, cfg.PublicURL, console.Credentials{
		Username: cfg.Username, Password: cfg.Password, PasswordHash: cfg.PasswordHash,
	})
	if err != nil {
		return err
	}
	m.console = c
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", c)
	mux.Handle("/", web.Handler())
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	m.logger.Info("starting web console", zap.String("addr", cfg.Listen))
	m.sc.Attach(func(done func(), stop <-chan struct{}) {
		defer done()
		errs := make(chan error, 1)
		go func() { errs <- srv.Serve(listener) }()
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
