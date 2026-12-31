package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"gitlab.com/go-extension/http"
	"gitlab.com/go-extension/http/httptest"

	C "github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	H "github.com/pmkol/mosdns-x/pkg/server/http_handler"
)

type proxyProbe struct {
	authorized, rejected, malformed, seen int
	meta                                  *C.RequestMeta
}

func (p *proxyProbe) Authorize(token string) (string, bool) {
	p.authorized++
	if token != "valid-token" {
		return "", false
	}
	return "user-id", true
}

func (p *proxyProbe) Rejected()        { p.rejected++ }
func (p *proxyProbe) Malformed()       { p.malformed++ }
func (p *proxyProbe) Seen(_, _ string) { p.seen++ }

func (p *proxyProbe) ServeDNS(_ context.Context, q *dns.Msg, meta *C.RequestMeta) (*dns.Msg, error) {
	p.meta = meta
	return new(dns.Msg).SetReply(q), nil
}

func TestProxyDoH(t *testing.T) {
	const ipHeader = "X-Real-IP"
	const versionHeader = "X-Client-Protocol"
	const path = "/private/valid-token"
	tcp := &reverseproxy.Config{TrustedProxies: []string{"172.18.0.2"}, ClientProtocolHeader: versionHeader}
	unix := &reverseproxy.Config{TrustUnixSocket: true, ClientProtocolHeader: versionHeader}
	require.NoError(t, tcp.Validate(false, ipHeader))
	require.NoError(t, unix.Validate(true, ipHeader))
	_, err := H.NewHandler(H.HandlerOpts{DNSHandler: new(proxyProbe), ReverseProxy: tcp, Path: "/private"})
	require.Error(t, err)

	wire, err := new(dns.Msg).SetQuestion("www.example.", dns.TypeA).Pack()
	require.NoError(t, err)
	for _, tc := range []struct {
		name, method, version, protocol string
		proxy                           *reverseproxy.Config
	}{
		{"container", "GET", "HTTP/3.0", C.ProtocolH3, tcp},
		{"socket", "POST", "HTTP/2.0", C.ProtocolH2, unix},
		{"missing version", "POST", "", C.ProtocolHTTPS, tcp},
		{"unknown version", "GET", "other", C.ProtocolHTTPS, tcp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := new(proxyProbe)
			handler, err := H.NewHandler(H.HandlerOpts{DNSHandler: p, Access: p, ReverseProxy: tc.proxy, Path: "/private", SrcIPHeader: ipHeader})
			require.NoError(t, err)
			var req *http.Request
			if tc.method == "GET" {
				req = httptest.NewRequest("GET", path+"?dns="+base64.RawURLEncoding.EncodeToString(wire), nil)
				req.Header.Set("Accept", "application/dns-message")
			} else {
				req = httptest.NewRequest("POST", path, bytes.NewReader(wire))
				req.Header.Set("Content-Type", "application/dns-message")
			}
			req.RemoteAddr = "172.18.0.2:8090"
			if tc.proxy == unix {
				req.RemoteAddr = "@"
			}
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("True-Client-IP", "203.0.113.5")
			req.Header.Set("X-Forwarded-For", "203.0.113.6")
			req.Header.Set(ipHeader, "2001:db8::1")
			if tc.version != "" {
				req.Header.Set(versionHeader, tc.version)
			}
			w := httptest.NewRecorder()
			(&eHandler{handler}).ServeHTTP(w, req)
			require.Equal(t, 200, w.Code)
			require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			require.NoError(t, new(dns.Msg).Unpack(w.Body.Bytes()))
			require.Equal(t, 1, p.seen)
			require.NotNil(t, p.meta)
			require.Equal(t, "user-id", p.meta.GetUserID())
			require.Equal(t, "2001:db8::1", p.meta.GetClientAddr().String())
			require.Equal(t, tc.protocol, p.meta.GetProtocol())
			require.Empty(t, p.meta.GetServerName())
			require.Nil(t, req.TLS)
		})
	}
}

func TestDirectDoHIgnoresRemoteProxyHeaders(t *testing.T) {
	p := new(proxyProbe)
	handler, err := H.NewHandler(H.HandlerOpts{DNSHandler: p, Access: p, Path: "/private", SrcIPHeader: "X-Real-IP"})
	require.NoError(t, err)
	wire, err := new(dns.Msg).SetQuestion("www.example.", dns.TypeA).Pack()
	require.NoError(t, err)
	req := httptest.NewRequest("POST", "https://dns.test/private/valid-token", bytes.NewReader(wire))
	req.TLS.NegotiatedProtocol = "h2"
	req.RemoteAddr = "192.0.2.5:5080"
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("X-Real-IP", "192.0.2.7")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Client-Protocol", "HTTP/3.0")
	w := httptest.NewRecorder()
	(&eHandler{handler}).ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.NotNil(t, p.meta)
	require.Equal(t, "192.0.2.5", p.meta.GetClientAddr().String())
	require.Equal(t, C.ProtocolH2, p.meta.GetProtocol())
	require.Equal(t, "dns.test", p.meta.GetServerName())
}

func TestProxyDoHRequiresTrustedPeerAndToken(t *testing.T) {
	proxy := &reverseproxy.Config{TrustedProxies: []string{"127.0.0.1"}}
	require.NoError(t, proxy.Validate(false, "X-Real-IP"))
	for _, tc := range []struct {
		name           string
		change         func(*http.Request, *H.HandlerOpts)
		authorizations int
	}{
		{"policy off", func(_ *http.Request, o *H.HandlerOpts) { o.ReverseProxy = nil }, 0},
		{"untrusted peer", func(r *http.Request, _ *H.HandlerOpts) { r.RemoteAddr = "192.0.2.1:1234" }, 0},
		{"missing scheme", func(r *http.Request, _ *H.HandlerOpts) { r.Header.Del("X-Forwarded-Proto") }, 0},
		{"repeated scheme", func(r *http.Request, _ *H.HandlerOpts) { r.Header.Add("X-Forwarded-Proto", "https") }, 0},
		{"missing IP", func(r *http.Request, _ *H.HandlerOpts) { r.Header.Del("X-Real-IP") }, 0},
		{"repeated IP", func(r *http.Request, _ *H.HandlerOpts) { r.Header.Add("X-Real-IP", "203.0.113.1") }, 0},
		{"encoded path", func(r *http.Request, _ *H.HandlerOpts) { r.URL.RawPath = "/private%2Fvalid-token" }, 0},
		{"missing token", func(r *http.Request, _ *H.HandlerOpts) { r.URL.Path = "/private/" }, 0},
		{"wrong token", func(r *http.Request, _ *H.HandlerOpts) { r.URL.Path = "/private/invalid-token" }, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := new(proxyProbe)
			opts := H.HandlerOpts{DNSHandler: p, Access: p, ReverseProxy: proxy, Path: "/private", SrcIPHeader: "X-Real-IP"}
			req := httptest.NewRequest("GET", "/private/valid-token", nil)
			req.RemoteAddr = "127.0.0.1:13800"
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("X-Real-IP", "192.0.2.1")
			req.Header.Set("X-Forwarded-For", "127.0.0.1")
			tc.change(req, &opts)
			handler, err := H.NewHandler(opts)
			require.NoError(t, err)
			w := httptest.NewRecorder()
			(&eHandler{handler}).ServeHTTP(w, req)
			require.Equal(t, 403, w.Code)
			require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
			require.Equal(t, &proxyProbe{authorized: tc.authorizations, rejected: 1}, p)
		})
	}
}

func TestDNSOnlyAnonymousRequiresTrustedProxy(t *testing.T) {
	wire, err := new(dns.Msg).SetQuestion("www.example.", dns.TypeA).Pack()
	require.NoError(t, err)
	for _, unix := range []bool{false, true} {
		proxy := &reverseproxy.Config{TrustUnixSocket: unix}
		if !unix {
			proxy.TrustedProxies = []string{"172.18.0.2"}
		}
		require.NoError(t, proxy.Validate(unix, "X-Real-IP"))
		for _, tc := range []struct {
			name string
			want int
		}{
			{"ok", 200}, {"ip", 403}, {"scheme", 403}, {"peer", 403}, {"token", 403}, {"malformed", 400},
		} {
			if unix && tc.name == "peer" {
				continue
			}
			t.Run(tc.name, func(t *testing.T) {
				p := new(proxyProbe)
				h, err := H.NewHandler(H.HandlerOpts{DNSHandler: p, Path: "/private", Anonymous: true, Counters: p, ReverseProxy: proxy, SrcIPHeader: "X-Real-IP"})
				require.NoError(t, err)
				body := wire
				if tc.name == "malformed" {
					body = wire[:len(wire)-2]
				}
				req := httptest.NewRequest("POST", "/private", bytes.NewReader(body))
				req.RemoteAddr = "172.18.0.2:8090"
				if unix {
					req.RemoteAddr = "@"
				}
				req.Header.Set("Content-Type", "application/dns-message")
				req.Header.Set("X-Forwarded-Proto", "https")
				req.Header.Set("X-Real-IP", "2001:db8::1")
				req.Header.Set("X-Forwarded-For", "172.18.0.2")
				switch tc.name {
				case "ip":
					req.Header.Add("X-Real-IP", "192.0.2.1")
				case "scheme":
					req.Header.Del("X-Forwarded-Proto")
				case "peer":
					req.RemoteAddr = "192.0.2.1:1234"
				case "token":
					req.URL.Path += "/invalid"
				}
				w := httptest.NewRecorder()
				(&eHandler{h}).ServeHTTP(w, req)
				require.Equal(t, tc.want, w.Code)
				require.Zero(t, p.authorized)
				require.Zero(t, p.seen)
				switch tc.want {
				case 200:
					require.NotNil(t, p.meta)
					require.Empty(t, p.meta.GetUserID())
					require.Equal(t, "2001:db8::1", p.meta.GetClientAddr().String())
				case 403:
					require.Equal(t, &proxyProbe{rejected: 1}, p)
				case 400:
					require.Equal(t, &proxyProbe{malformed: 1}, p)
				}
			})
		}
	}
}
