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
	c, err := console.Open(cfg.DataDir, cfg.PublicURL)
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

// Cache plugins count calls to their own instances (including replay).
// Sample their existing counters instead of gathering all process metrics.
type cacheCounters interface {
	Tag() string
	CacheCounters() (queries, hits, lazyHits uint64)
}

func (m *Mosdns) monitorCaches() {
	var caches []cacheCounters
	for _, p := range m.plugins {
		if c, ok := p.(cacheCounters); ok {
			caches = append(caches, c)
		}
	}
	if len(caches) == 0 {
		return
	}
	m.sc.Attach(func(done func(), stop <-chan struct{}) {
		defer done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		prev := make([]dnsstats.Cache, len(caches))
		sample := func(now time.Time) {
			for i, c := range caches {
				q, h, l := c.CacheCounters()
				last := prev[i]
				if q == last.Queries && h == last.Hits && l == last.LazyHits {
					continue
				}
				m.console.Stats().RecordCache(now, dnsstats.Cache{Name: c.Tag(), Queries: q - last.Queries, Hits: h - last.Hits, LazyHits: l - last.LazyHits})
				prev[i] = dnsstats.Cache{Queries: q, Hits: h, LazyHits: l}
			}
		}
		for {
			select {
			case now := <-ticker.C:
				sample(now)
			case <-stop:
				sample(time.Now())
				return
			}
		}
	})
}

func init() {
	var file, dir string
	var stdin bool
	cmd := &cobra.Command{
		Use: "admin-password", Short: "Set or reset the web administrator password offline.",
		Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir != "" {
				if err := os.Chdir(dir); err != nil {
					return err
				}
			}
			cfg, _, err := loadConfig(file)
			if err != nil {
				return err
			}
			if cfg.Console == nil {
				return errors.New("missing console section in main config")
			}
			if err := mergeInclude(cfg, 0, []string{file}); err != nil {
				return err
			}
			if _, err := validateConsole(cfg); err != nil {
				return err
			}
			password, err := readAdminPassword(stdin)
			if err != nil {
				return err
			}
			defer clear(password)
			if err := console.SetPassword(cfg.Console.DataDir, password); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Administrator password saved.")
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "config", "c", "", "config file")
	cmd.Flags().StringVarP(&dir, "dir", "d", "", "working dir")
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
