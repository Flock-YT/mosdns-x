// Package reverseproxy authenticates the immediate HTTP peer before accepting
// forwarded metadata. Client identity and the external HTTP version are never
// used to decide whether the peer is trusted.
package reverseproxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"

	"go4.org/netipx"
	"golang.org/x/net/http/httpguts"
)

// Config is validated once per listener, before serving any requests.
type Config struct {
	TrustedProxies       []string `yaml:"trusted_proxies"`
	TrustUnixSocket      bool     `yaml:"trust_unix_socket"`
	ClientProtocolHeader string   `yaml:"client_protocol_header"`

	peers *netipx.IPSet
	unix  bool
}

// Validate compiles the allowlist. A Unix socket authenticates peers by file
// permissions, never by parsing a client-controlled Unix address as an IP.
func (c *Config) Validate(uds bool, ipHeader string) error {
	c.peers, c.unix = nil, false
	for _, name := range []string{ipHeader, c.ClientProtocolHeader} {
		if name == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) || strings.EqualFold(name, "X-Forwarded-Proto") {
			return errors.New("invalid forwarding header or reserved X-Forwarded-Proto")
		}
	}
	if ipHeader != "" && strings.EqualFold(ipHeader, c.ClientProtocolHeader) {
		return errors.New("client_protocol_header must differ from get_user_ip_from_header")
	}
	if uds {
		if !c.TrustUnixSocket || len(c.TrustedProxies) != 0 {
			return errors.New("uds requires trust_unix_socket and no trusted_proxies")
		}
		c.unix = true
		return nil
	}
	if c.TrustUnixSocket || len(c.TrustedProxies) == 0 {
		return errors.New("TCP requires trusted_proxies and no trust_unix_socket")
	}
	var peers netipx.IPSetBuilder
	for i, value := range c.TrustedProxies {
		if addr, err := netip.ParseAddr(value); err == nil && addr.Zone() == "" && !addr.Unmap().IsUnspecified() {
			peers.Add(addr.Unmap())
			continue
		}
		p, err := netip.ParsePrefix(value)
		if err != nil || p.Addr().Is4In6() || p != p.Masked() || p.Bits() == 0 {
			return fmt.Errorf("trusted_proxies[%d] must be an IP or a network prefix with nonzero length", i)
		}
		peers.AddPrefix(p)
	}
	set, err := peers.IPSet()
	if err != nil {
		return err
	}
	for _, p := range set.Prefixes() {
		if p.Bits() == 0 {
			return errors.New("trusted_proxies must not cover every address")
		}
	}
	c.peers = set
	return nil
}

// Header is shared by the two HTTP implementations used by MosDNS.
type Header interface {
	Values(string) []string
}

func single(h Header, name string) string {
	if v := h.Values(name); len(v) == 1 {
		return v[0]
	}
	return ""
}

// Check verifies the transport peer, not X-Forwarded-For or any PROXY address.
// A configured IP header must contain exactly one address set by the proxy.
func (c *Config) Check(remoteAddr string, h Header, ipHeader string) (netip.Addr, bool) {
	var client netip.Addr
	if !c.unix {
		peer, err := netip.ParseAddrPort(remoteAddr)
		if err != nil || c.peers == nil || !c.peers.Contains(peer.Addr().Unmap()) {
			return netip.Addr{}, false
		}
		client = peer.Addr().Unmap()
	}
	if single(h, "X-Forwarded-Proto") != "https" {
		return netip.Addr{}, false
	}
	if ipHeader != "" {
		addr, err := netip.ParseAddr(single(h, ipHeader))
		if err != nil || addr.Zone() != "" || addr.Unmap().IsUnspecified() {
			return netip.Addr{}, false
		}
		client = addr.Unmap()
	}
	return client, true
}

// ClientProtocol is only for reporting after Check. Never infer the client
// version from the upstream connection or use it as proof of TLS.
func (c *Config) ClientProtocol(h Header) string {
	if c.ClientProtocolHeader != "" {
		switch single(h, c.ClientProtocolHeader) {
		case "HTTP/2", "HTTP/2.0":
			return "h2"
		case "HTTP/3", "HTTP/3.0":
			return "h3"
		}
	}
	return ""
}

type verifiedHTTPS struct{}

// WrapPanel guards the entire management site, including static resources.
func (c *Config) WrapPanel(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := c.Check(r.RemoteAddr, r.Header, ""); !ok || r.Host == "" {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), verifiedHTTPS{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// VerifiedHTTPS reports only the result of the listener's peer check.
func VerifiedHTTPS(r *http.Request) bool {
	return r.Context().Value(verifiedHTTPS{}) == true
}
