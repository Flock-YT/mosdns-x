package server_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	etls "gitlab.com/go-extension/tls"

	C "github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/server"
	H "github.com/pmkol/mosdns-x/pkg/server/http_handler"
	"github.com/pmkol/mosdns-x/pkg/upstream"
	"github.com/pmkol/mosdns-x/pkg/utils"
)

type protocolEcho struct{ t *testing.T }

func (e protocolEcho) ServeDNS(_ context.Context, q *dns.Msg, meta *C.RequestMeta) (*dns.Msg, error) {
	if proto := meta.GetProtocol(); proto == C.ProtocolH2 || proto == C.ProtocolH3 {
		if q.IsEdns0() == nil || q.Len() != dns.MaxMsgSize {
			e.t.Errorf("%s received %d DNS bytes, want %d with EDNS", proto, q.Len(), dns.MaxMsgSize)
		}
	}
	r := new(dns.Msg).SetReply(q)
	r.Answer = []dns.RR{&dns.TXT{
		Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
		Txt: []string{meta.GetProtocol()},
	}}
	return r, nil
}

func TestTransportRoundTrip(t *testing.T) {
	testTransportRoundTrip(t, false)
}

func TestDNSOnlyDirectDoH(t *testing.T) {
	testTransportRoundTrip(t, true)
}

func testTransportRoundTrip(t *testing.T, anonymous bool) {
	cert, err := utils.GenerateCertificate("dns.test")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots.AddCert(leaf)
	for _, tc := range []struct{ scheme, protocol, alpn string }{
		{"udp", C.ProtocolUDP, ""},
		{"tcp", C.ProtocolTCP, ""},
		{"dot", C.ProtocolTLS, "dot"},
		{"doq", C.ProtocolQUIC, "doq"},
		{"doh", C.ProtocolH2, "h2"},
		{"doh3", C.ProtocolH3, "h3"},
	} {
		if anonymous && tc.scheme != "doh" && tc.scheme != "doh3" {
			continue
		}
		t.Run(tc.scheme, func(t *testing.T) {
			handler := protocolEcho{t}
			h, err := H.NewHandler(H.HandlerOpts{DNSHandler: handler, Path: "/dns-query", Anonymous: anonymous})
			if err != nil {
				t.Fatal(err)
			}
			s := server.NewServer(server.ServerOpts{DNSHandler: handler, HttpHandler: h})
			addr, serve := listen(t, s, cert, tc.scheme, tc.alpn)
			done := make(chan error, 1)
			go func() { done <- serve() }()
			defer func() {
				s.Close()
				select {
				case err := <-done:
					if err != server.ErrServerClosed {
						t.Errorf("serve: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Error("server failed to stop")
				}
			}()

			u, err := upstream.NewUpstream(tc.scheme+"://dns.test/dns-query", &upstream.Opt{
				DialAddr: addr,
				RootCAs:  roots,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer u.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			q := new(dns.Msg).SetQuestion("transport.test.", dns.TypeTXT)
			if tc.protocol == C.ProtocolH2 || tc.protocol == C.ProtocolH3 {
				q.SetEdns0(dns.MaxMsgSize, false)
				padding := new(dns.EDNS0_PADDING)
				q.IsEdns0().Option = []dns.EDNS0{padding}
				padding.Padding = make([]byte, dns.MaxMsgSize-q.Len())
				wire, err := q.Pack()
				if err != nil || len(wire) != dns.MaxMsgSize {
					t.Fatalf("packing maximum DNS message: size=%d err=%v", len(wire), err)
				}
			}
			r, err := u.ExchangeContext(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if !r.Response || r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 {
				t.Fatalf("unexpected reply: %v", r)
			}
			txt, ok := r.Answer[0].(*dns.TXT)
			if !ok || len(txt.Txt) != 1 || txt.Txt[0] != tc.protocol {
				t.Fatalf("want %s, got %v", tc.protocol, r.Answer)
			}
		})
	}
}

func listen(t *testing.T, s *server.Server, cert tls.Certificate, scheme, alpn string) (string, func() error) {
	t.Helper()
	switch scheme {
	case "udp", "doq", "doh3":
		c, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		addr := c.LocalAddr().String()
		if scheme == "udp" {
			return addr, func() error { return s.ServeUDP(c) }
		}
		l, err := quic.ListenEarly(c, &tls.Config{
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{alpn},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		if scheme == "doq" {
			return addr, func() error { return s.ServeQUIC(l) }
		}
		return addr, func() error { return s.ServeH3(l) }
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	if alpn != "" {
		l = etls.NewListener(l, &etls.Config{
			Certificates: []etls.Certificate{{Certificate: cert.Certificate, PrivateKey: cert.PrivateKey}},
			NextProtos:   []string{alpn},
		})
	}
	if scheme == "doh" {
		return l.Addr().String(), func() error { return s.ServeHTTP(l) }
	}
	return l.Addr().String(), func() error { return s.ServeTCP(l) }
}
