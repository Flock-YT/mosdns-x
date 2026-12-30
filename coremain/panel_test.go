package coremain

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/pkg/console"
	"github.com/pmkol/mosdns-x/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestPanelConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, tc := range []struct{ fields, want string }{
		{"listen: '192.168.1.1:9090'", "console.listen"},
		{"listen: '192.168.1.1:9090', allow_insecure_http: true", ""},
		{"listen: '[fd00::1]:9090', allow_insecure_http: true", ""},
		{"listen: ':9090', allow_insecure_http: true", "console.listen"},
		{"listen: '0.0.0.0:9090', allow_insecure_http: true", "console.listen"},
		{"listen: '[::]:9090', allow_insecure_http: true", "console.listen"},
		{"listen: '203.0.113.1:9090', allow_insecure_http: true", "console.listen"},
		{"listen: '192.168.0.1:0', allow_insecure_http: true", "console.listen"},
		{"listen: ':9443', cert: a, key: b", ""},
		{"listen: '203.0.113.1:9443', cert: a, key: b", ""},
		{"listen: ':9443', cert: a", "console.key"},
		{"key: b", "console.cert"},
		{"cert: null, key: null", "console.cert"},
		{"cert: '', key: ''", "console.cert"},
		{"cert: a, key: 123", "console.key"},
		{"allow_insecure_http: 'true'", "allow_insecure_http"},
		{"allow_insecure_http: 1", "allow_insecure_http"},
		{"allow_insecure_http: null", "allow_insecure_http"},
		{"allow_insecure_http: true, cert: a, key: b", "allow_insecure_http"},
		{"uds: true, allow_insecure_http: true", "uds"},
		{"uds: true, cert: a, key: b", "uds"},
		{"reverse_proxy: {trusted_proxies: [127.0.0.1]}, cert: a, key: b", "reverse_proxy"},
		{"reverse_proxy: {trusted_proxies: [127.0.0.1]}, allow_insecure_http: true", "reverse_proxy"},
	} {
		t.Run(tc.fields, func(t *testing.T) {
			require.NoError(t, os.WriteFile(path, []byte("console: {"+tc.fields+"}\n"), 0600))
			cfg, _, err := loadConfig(path)
			if err == nil {
				_, err = validateConsole(cfg)
			}
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.want)
			}
		})
	}
}

func panelCertificate(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	dir := t.TempDir()
	pair, err := utils.GenerateCertificate("admin.test")
	require.NoError(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certPath, keyPath := filepath.Join(dir, "admin.pem"), filepath.Join(dir, "admin.key")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	require.NoError(t, os.WriteFile(certPath, certPEM, 0600))
	require.NoError(t, os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(certPEM))
	return certPath, keyPath, roots
}

func TestPanelCertificateFailure(t *testing.T) {
	cert, _, _ := panelCertificate(t)
	_, otherKey, _ := panelCertificate(t)
	for _, key := range []string{otherKey, otherKey + ".missing"} {
		c := &ConsoleConfig{Listen: freeListener(t), Cert: cert, Key: key, DataDir: filepath.Join(t.TempDir(), "data")}
		err := runMosdns(t.Context(), &Config{Console: c})
		require.ErrorContains(t, err, "console.cert")
		require.NoDirExists(t, c.DataDir)
	}
}

func TestPanelDirect(t *testing.T) {
	const pluginType = "test_panel_source"
	RegNewPluginFunc(pluginType, func(bp *BP, _ any) (Plugin, error) {
		return &struct {
			*BP
			ordinaryResolver
		}{BP: bp}, nil
	}, nil)
	defer DelPluginType(pluginType)
	cert, key, roots := panelCertificate(t)
	for _, mode := range []string{"lan", "https"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			panel := &ConsoleConfig{Listen: freeListener(t), DataDir: filepath.Join(dir, "data"), Password: "test panel password"}
			scheme := "http"
			transport := &http.Transport{}
			if mode == "https" {
				scheme = "https"
				panel.Cert, panel.Key = cert, key
				transport.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "admin.test"}
				transport.ForceAttemptHTTP2 = true
			} else {
				panel.AllowInsecureHTTP = true
			}
			socket, err := net.ListenPacket("udp", "127.0.0.1:0")
			require.NoError(t, err)
			addr := socket.LocalAddr().String()
			require.NoError(t, socket.Close())
			for addr == panel.Listen {
				panel.Listen = freeListener(t)
			}
			cfg := &Config{
				Console: panel,
				Plugins: []PluginConfig{{Tag: "test", Type: pluginType}},
				Servers: []ServerConfig{{Exec: "test", Listeners: []*ServerListenerConfig{{Protocol: "udp", Addr: addr}}}},
			}
			cfg.Log.File = filepath.Join(dir, "test.log")
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- runMosdns(ctx, cfg) }()
			defer func() {
				cancel()
				select {
				case err := <-done:
					require.NoError(t, err)
				case <-time.After(5 * time.Second):
					t.Error("shutdown timed out")
				}
			}()
			origin := scheme + "://" + panel.Listen
			client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
			defer client.CloseIdleConnections()
			require.Eventually(t, func() bool {
				resp, err := client.Get(origin + "/")
				if err != nil {
					return false
				}
				resp.Body.Close()
				return resp.StatusCode == 200
			}, 5*time.Second, 20*time.Millisecond)
			req, err := http.NewRequest("POST", origin+"/api/v1/login", strings.NewReader(`{"username":"root","password":"test panel password"}`))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
			req.Header.Set("X-Forwarded-Proto", "https")
			resp, err := client.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, 200, resp.StatusCode)
			require.Len(t, resp.Cookies(), 1)
			require.Equal(t, mode == "https", resp.Cookies()[0].Secure)
			if mode == "https" {
				require.Equal(t, 2, resp.ProtoMajor)
			}
			data, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NotContains(t, string(data), cert)
			require.NotContains(t, string(data), key)
			var session struct{ Listeners []console.Listener }
			require.NoError(t, json.Unmarshal(data, &session))
			require.Len(t, session.Listeners, 2)
			require.Equal(t, mode, session.Listeners[0].PanelMode)
			require.Empty(t, session.Listeners[1].PanelMode)
			query := new(dns.Msg).SetQuestion("panel.test.", dns.TypeA)
			reply, err := dns.Exchange(query, addr)
			require.NoError(t, err)
			require.Equal(t, dns.RcodeSuccess, reply.Rcode)
		})
	}
}
