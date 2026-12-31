/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package http_handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"strings"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go/http3"
	"go.uber.org/zap"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/pool"
	C "github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/pmkol/mosdns-x/pkg/server/dns_handler"
)

var nopLogger = zap.NewNop()

// Access is installed only on protected DoH listeners. A connection can
// serve requests for different users, so authorization is per request.
type Access interface {
	Authorize(token string) (string, bool)
	Seen(id, token string)
	Counters
}

// Counters records only anonymous outcomes. This keeps collection independent
// of whether the endpoint requires a user credential.
type Counters interface {
	Rejected()
	Malformed()
}

type HandlerOpts struct {
	// DNSHandler is required.
	DNSHandler dns_handler.Handler

	// Path specifies the query endpoint. If it is empty, Handler
	// will ignore the request path.
	Path   string
	Access Access
	// Anonymous explicitly selects a strict, tokenless DNS-only endpoint.
	// The zero value preserves the legacy handler and its header behavior.
	Anonymous bool
	Counters  Counters

	// ReverseProxy enables HTTP from a trusted proxy on a protected listener.
	// The listener validates the policy against its transport before serving.
	ReverseProxy *reverseproxy.Config

	// SrcIPHeader names the client IP header. Only unprotected listeners
	// automatically check True-Client-IP, X-Real-IP and X-Forwarded-For.
	SrcIPHeader string

	// Logger specifies the logger which Handler writes its log to.
	// Default is a nop logger.
	Logger *zap.Logger
}

func (opts *HandlerOpts) Init() error {
	if opts.DNSHandler == nil {
		return errors.New("nil dns handler")
	}
	if opts.Access != nil {
		if opts.Anonymous {
			return errors.New("cannot combine anonymous DNS and token authentication")
		}
		opts.Counters = opts.Access
	}
	if opts.ReverseProxy != nil && !opts.strict() {
		return errors.New("DNS reverse proxy requires access control")
	}
	if opts.strict() && (opts.Path == "" || strings.HasSuffix(opts.Path, "/") && !(opts.Anonymous && opts.Path == "/")) {
		return errors.New("protected DNS requires a base path without a trailing slash")
	}
	if opts.Logger == nil {
		opts.Logger = nopLogger
	}
	return nil
}

func (opts *HandlerOpts) strict() bool { return opts.Access != nil || opts.Anonymous }

type Handler struct {
	opts HandlerOpts
}

func NewHandler(opts HandlerOpts) (*Handler, error) {
	if err := opts.Init(); err != nil {
		return nil, err
	}
	return &Handler{opts: opts}, nil
}

func (h *Handler) warnErr(req Request, err error) {
	// RequestURI includes credentials and, for GET, the DNS question.
	if h.opts.strict() {
		h.opts.Logger.Warn("protected DNS request failed")
		return
	}
	h.opts.Logger.Warn(err.Error(), zap.String("from", req.GetRemoteAddr()), zap.String("method", req.Method()))
}

type ResponseWriter interface {
	Header() Header
	Write([]byte) (int, error)
	WriteHeader(statusCode int)
}

type Header interface {
	Get(key string) string
	Values(key string) []string
	Set(key string, value string)
}

type Request interface {
	URL() *url.URL
	TLS() *TlsInfo
	Body() io.ReadCloser
	Header() Header
	Method() string
	Context() context.Context
	RequestURI() string
	GetRemoteAddr() string
	SetRemoteAddr(addr string)
}

type TlsInfo struct {
	Version            uint16
	ServerName         string
	NegotiatedProtocol string
}

func (h *Handler) ServeHTTP(w ResponseWriter, req Request) {
	meta := new(C.RequestMeta)
	access := h.opts.Access
	tlsInfo := req.TLS()
	proxy := h.opts.ReverseProxy
	var token string
	if h.opts.strict() {
		w.Header().Set("Cache-Control", "private, no-store")
		secure := tlsInfo != nil
		if proxy != nil {
			ip, trusted := proxy.Check(req.GetRemoteAddr(), req.Header(), h.opts.SrcIPHeader)
			secure = tlsInfo == nil && trusted
			meta.SetClientAddr(ip)
		}
		u := req.URL()
		allowed := secure && u.RawPath == "" && u.EscapedPath() == u.Path
		if access == nil {
			allowed = allowed && u.Path == h.opts.Path
		} else {
			var id string
			var ok bool
			token, ok = strings.CutPrefix(u.Path, h.opts.Path+"/")
			if allowed && ok && token != "" && !strings.Contains(token, "/") {
				id, ok = access.Authorize(token)
			}
			allowed = ok && id != ""
			meta.SetUserID(id)
		}
		if !allowed {
			if h.opts.Counters != nil {
				h.opts.Counters.Rejected()
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
	} else if len(h.opts.Path) != 0 && req.URL().Path != h.opts.Path {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("invalid request path"))
		h.warnErr(req, errors.New("invalid request path"))
		return
	}
	if proxy != nil {
		protocol := proxy.ClientProtocol(req.Header())
		if protocol == "" {
			protocol = C.ProtocolHTTPS
		}
		meta.SetProtocol(protocol)
	} else {
		h.setDirectMetadata(req, tlsInfo, meta)
	}

	m, err := h.readQuery(w, req)
	if err != nil {
		if h.opts.Counters != nil {
			h.opts.Counters.Malformed()
		} else {
			h.warnErr(req, err)
		}
		return
	}
	if access != nil {
		access.Seen(meta.GetUserID(), token)
	}
	h.answer(w, req, m, meta)
}

func (h *Handler) setDirectMetadata(req Request, tlsInfo *TlsInfo, meta *C.RequestMeta) {
	if h.opts.strict() {
		// Do not let an authenticated user spoof IP-based plugin rules.
		if peer, err := netip.ParseAddrPort(req.GetRemoteAddr()); err == nil {
			meta.SetClientAddr(peer.Addr())
			if peer.Addr().IsLoopback() && h.opts.SrcIPHeader != "" {
				ip, _, _ := strings.Cut(req.Header().Get(h.opts.SrcIPHeader), ",")
				if addr, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
					meta.SetClientAddr(addr)
				}
			}
		}
	} else if addr, err := getRemoteAddr(req, h.opts.SrcIPHeader); err == nil {
		meta.SetClientAddr(addr)
	}

	if tlsInfo != nil {
		meta.SetServerName(tlsInfo.ServerName)
		switch tlsInfo.NegotiatedProtocol {
		case http3.NextProtoH3:
			meta.SetProtocol(C.ProtocolH3)
		case "h2":
			meta.SetProtocol(C.ProtocolH2)
		default:
			meta.SetProtocol(C.ProtocolHTTPS)
		}
	} else {
		meta.SetProtocol(C.ProtocolHTTP)
	}
}

func (h *Handler) readQuery(w ResponseWriter, req Request) (*dns.Msg, error) {
	var b []byte
	var err error

	switch req.Method() {
	case http.MethodGet:
		accept := req.Header().Get("Accept")
		if accept == "" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("missing Accept header"))
			return nil, errors.New("missing Accept header")
		}
		var matched bool
		for _, v := range strings.Split(accept, ",") {
			mediatype := strings.TrimSpace(strings.SplitN(v, ";", 2)[0])
			if mediatype == "application/dns-message" {
				matched = true
				break
			}
		}
		if !matched {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("invalid Accept header"))
			return nil, errors.New("invalid Accept header")
		}

		s := req.URL().Query().Get("dns")
		if len(s) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("no dns param"))
			return nil, errors.New("no dns param")
		}

		b, err = base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("invalid dns param"))
			return nil, err
		}
	case http.MethodPost:
		if contentType := req.Header().Get("Content-Type"); contentType != "application/dns-message" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("invalid Content-Type header"))
			return nil, errors.New("invalid Content-Type header")
		}

		b, err = io.ReadAll(io.LimitReader(req.Body(), dns.MaxMsgSize+1))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("invalid request body"))
			return nil, err
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		w.Write([]byte("invalid request method"))
		return nil, errors.New("invalid method")
	}

	// read msg
	m := new(dns.Msg)
	if len(b) > dns.MaxMsgSize {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return nil, errors.New("DNS message too large")
	}
	if h.opts.strict() && !completeQuestion(b) {
		w.WriteHeader(http.StatusBadRequest)
		return nil, errors.New("expected a single complete DNS question")
	}
	if err := m.Unpack(b); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("invalid request message"))
		return nil, err
	}
	if h.opts.strict() && (m.Response || m.Opcode != dns.OpcodeQuery || len(m.Question) != 1) {
		w.WriteHeader(http.StatusBadRequest)
		return nil, errors.New("expected a single DNS question")
	}
	return m, nil
}

// dns.Msg.Unpack tolerates EOF after QNAME or QTYPE. Check the wire bounds
// of all three fields without decoding the name twice or treating a zero
// value as a missing field. Unpack still validates compression pointers.
func completeQuestion(wire []byte) bool {
	var p dnsmessage.Parser
	_, err := p.Start(wire)
	return err == nil && p.SkipQuestion() == nil && p.SkipQuestion() == dnsmessage.ErrSectionDone
}

func (h *Handler) answer(w ResponseWriter, req Request, m *dns.Msg, meta *C.RequestMeta) {
	if m.Id != 0 {
		h.opts.Logger.Debug(fmt.Sprintf("irregular message id: %d", m.Id))
	}

	r, err := h.opts.DNSHandler.ServeDNS(req.Context(), m, meta)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("handle response failed"))
		h.warnErr(req, fmt.Errorf("handle response failed: %s", err))
		return
	}

	b, buf, err := pool.PackBuffer(r)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("pack response failed"))
		h.warnErr(req, fmt.Errorf("pack response failed: %s", err))
		return
	}
	defer buf.Release()

	w.Header().Set("Content-Type", "application/dns-message")
	if !h.opts.strict() {
		w.Header().Set("Cache-Control", fmt.Sprintf("max-age=%d", dnsutils.GetMinimalTTL(r)))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(b); err != nil {
		h.warnErr(req, fmt.Errorf("write response failed: %s", err))
		return
	}
}

func getRemoteAddr(req Request, customHeader string) (netip.Addr, error) {
	if tcip := req.Header().Get("True-Client-IP"); tcip != "" {
		if addr, err := netip.ParseAddr(tcip); err == nil {
			req.SetRemoteAddr(tcip)
			return addr, nil
		}
	}
	if xrip := req.Header().Get("X-Real-IP"); xrip != "" {
		if addr, err := netip.ParseAddr(xrip); err == nil {
			req.SetRemoteAddr(xrip)
			return addr, nil
		}
	}
	if xff := req.Header().Get("X-Forwarded-For"); xff != "" {
		ip, _, _ := strings.Cut(xff, ",")
		if addr, err := netip.ParseAddr(ip); err == nil {
			req.SetRemoteAddr(ip)
			return addr, nil
		}
	}
	if customHeader != "" && !contain([]string{"True-Client-IP", "X-Real-IP", "X-Forwarded-For"}, customHeader) {
		if ip := req.Header().Get(customHeader); ip != "" {
			if addr, err := netip.ParseAddr(ip); err == nil {
				req.SetRemoteAddr(ip)
				return addr, nil
			}
		}
	}
	addrport, err := netip.ParseAddrPort(req.GetRemoteAddr())
	if err != nil {
		return netip.Addr{}, err
	}
	return addrport.Addr(), nil
}

func contain[T any](arr []T, it T) bool {
	for _, item := range arr {
		if reflect.DeepEqual(it, item) {
			return true
		}
	}
	return false
}
