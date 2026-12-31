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

package coremain

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/pires/go-proxyproto"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/coremain/listen"
	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
	"github.com/pmkol/mosdns-x/pkg/server"
	D "github.com/pmkol/mosdns-x/pkg/server/dns_handler"
	H "github.com/pmkol/mosdns-x/pkg/server/http_handler"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
)

const defaultQueryTimeout = time.Second * 5

func (m *Mosdns) startServers(cfg *ServerConfig, serverID string) error {
	if len(cfg.Listeners) == 0 {
		return errors.New("no server listener is configured")
	}
	if len(cfg.Exec) == 0 {
		return errors.New("empty entry")
	}

	entry := m.execs[cfg.Exec]
	if entry == nil {
		return fmt.Errorf("cannot find entry %s", cfg.Exec)
	}

	queryTimeout := defaultQueryTimeout
	if cfg.Timeout > 0 {
		queryTimeout = time.Duration(cfg.Timeout) * time.Second
	}

	dnsHandler, err := D.NewEntryHandler(D.EntryHandlerOpts{
		Logger:             m.logger,
		Entry:              entry,
		QueryTimeout:       queryTimeout,
		RecursionAvailable: true,
	})
	if err != nil {
		return fmt.Errorf("failed to init entry handler, %w", err)
	}

	for _, lc := range cfg.Listeners {
		handler := lifecycleHandler{
			m: m, handler: dnsHandler, serverID: serverID,
			doh: lc.isDoH(), protocol: lc.protocolName(),
		}
		if err := m.startServerListener(lc, handler); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mosdns) startServerListener(cfg *ServerListenerConfig, dnsHandler lifecycleHandler) error {
	if len(cfg.Addr) == 0 {
		return errors.New("no address to bind")
	}

	m.logger.Info("starting server", zap.String("proto", cfg.Protocol), zap.String("addr", cfg.Addr))

	idleTimeout := time.Duration(0)
	if cfg.IdleTimeout > 0 {
		idleTimeout = time.Duration(cfg.IdleTimeout) * time.Second
	}

	httpOpts := H.HandlerOpts{
		DNSHandler:   dnsHandler,
		Path:         cfg.URLPath,
		SrcIPHeader:  cfg.GetUserIPFromHeader,
		ReverseProxy: cfg.ReverseProxy,
		Logger:       m.logger,
	}
	if dnsHandler.doh && (m.dnsOnly || m.console != nil) {
		if m.consolePath != "" {
			httpOpts.Path = m.consolePath
		} else if httpOpts.Path == "" {
			httpOpts.Path = "/dns-query"
		}
		httpOpts.Anonymous = m.dnsOnly && !m.tokenAuth
		if m.console != nil {
			access := consoleAccess{m.console, dnsHandler.serverID}
			if httpOpts.Anonymous {
				httpOpts.Counters = access
			} else {
				httpOpts.Access = access
			}
		}
	}
	httpHandler, err := H.NewHandler(httpOpts)
	if err != nil {
		return fmt.Errorf("failed to init http handler, %w", err)
	}

	opts := server.ServerOpts{
		DNSHandler:  dnsHandler,
		HttpHandler: httpHandler,
		Cert:        cfg.Cert,
		Key:         cfg.Key,
		KernelTX:    cfg.KernelTX,
		KernelRX:    cfg.KernelRX,
		IdleTimeout: idleTimeout,
		Logger:      m.logger,
	}
	s := server.NewServer(opts)

	// helper func for proxy protocol listener
	requirePP := func(_ net.Addr) (proxyproto.Policy, error) {
		return proxyproto.REQUIRE, nil
	}

	config := listen.CreateListenConfig(cfg.UnixDomainSocket)
	abstract := strings.HasPrefix(cfg.Addr, "@")
	ctx := context.Background()

	var run func() error
	switch cfg.Protocol {
	case "", "udp", "quic", "doq", "h3", "doh3":
		var conn net.PacketConn
		var err error
		if cfg.UnixDomainSocket {
			if !abstract {
				os.Remove(cfg.Addr)
			}
			conn, err = config.ListenPacket(ctx, "unixgram", cfg.Addr)
			if !abstract {
				os.Chmod(cfg.Addr, 0x777)
			}
		} else {
			conn, err = config.ListenPacket(ctx, "udp", cfg.Addr)
		}
		if err != nil {
			return err
		}
		switch cfg.Protocol {
		case "", "udp":
			run = func() error { return s.ServeUDP(conn) }
		case "quic", "doq":
			l, err := s.CreateQUICListner(conn, []string{"doq"})
			if err != nil {
				conn.Close()
				return err
			}
			run = func() error { defer conn.Close(); return s.ServeQUIC(l) }
		case "h3", "doh3":
			l, err := s.CreateQUICListner(conn, []string{"h3"})
			if err != nil {
				conn.Close()
				return err
			}
			run = func() error { defer conn.Close(); return s.ServeH3(l) }
		}
	case "tcp", "http", "tls", "dot", "https", "doh":
		var l net.Listener
		var err error
		if cfg.ReverseProxy != nil {
			if cfg.UnixDomainSocket {
				l, err = reverseproxy.ListenUnix(ctx, cfg.Addr)
			} else {
				// Avoid sharing a socket with another listener using SO_REUSEPORT.
				l, err = net.Listen("tcp", cfg.Addr)
			}
		} else if cfg.UnixDomainSocket {
			if !abstract {
				os.Remove(cfg.Addr)
			}
			l, err = config.Listen(ctx, "unix", cfg.Addr)
			if !abstract {
				os.Chmod(cfg.Addr, 0x777)
			}
		} else {
			l, err = config.Listen(ctx, "tcp", cfg.Addr)
		}
		if err != nil {
			return err
		}
		if cfg.ProxyProtocol {
			l = &proxyproto.Listener{Listener: l, Policy: requirePP}
		}
		switch cfg.Protocol {
		case "tcp":
			run = func() error { return s.ServeTCP(l) }
		case "tls", "dot":
			tlsListener, err := s.CreateETLSListner(l, []string{"dot"})
			if err != nil {
				l.Close()
				return err
			}
			run = func() error { return s.ServeTCP(tlsListener) }
		case "http":
			run = func() error { return s.ServeHTTP(l) }
		case "https", "doh":
			tlsListener, err := s.CreateETLSListner(l, []string{"h2"})
			if err != nil {
				l.Close()
				return err
			}
			run = func() error { return s.ServeHTTP(tlsListener) }
		}
	default:
		return fmt.Errorf("unknown protocol: [%s]", cfg.Protocol)
	}

	m.sc.Attach(func(done func(), closeSignal <-chan struct{}) {
		defer done()
		errChan := make(chan error, 1)
		go func() {
			errChan <- run()
		}()
		select {
		case err := <-errChan:
			m.sc.SendCloseSignal(fmt.Errorf("server exited, %w", err))
		case <-closeSignal:
			s.Close()
			<-errChan
		}
	})

	return nil
}

type lifecycleHandler struct {
	serverID, protocol string
	doh                bool
	m                  *Mosdns
	handler            *D.EntryHandler
}

func (h lifecycleHandler) ServeDNS(ctx context.Context, msg *dns.Msg, meta *query_context.RequestMeta) (*dns.Msg, error) {
	return h.ServeDNSWithFinalizer(ctx, msg, meta, nil)
}

// ServeDNSWithFinalizer applies transport changes (UDP truncation) to the
// actual reply before taking the answer snapshot.
func (h lifecycleHandler) ServeDNSWithFinalizer(ctx context.Context, msg *dns.Msg, meta *query_context.RequestMeta, finalize func(q, r *dns.Msg)) (*dns.Msg, error) {
	if !h.m.beginQuery() {
		return nil, errors.New("server is closing")
	}
	defer h.m.queryWG.Done()
	resolve := func(trace *query_context.ResponseTrace) (*dns.Msg, error) {
		response, err := h.handler.ServeDNSWithTrace(ctx, msg, meta, trace)
		if finalize != nil && err == nil && response != nil {
			finalize(msg, response)
		}
		return response, err
	}
	if h.m.console == nil {
		return resolve(nil)
	}
	if h.doh && (meta == nil || (h.m.tokenAuth && meta.GetUserID() == "") || len(msg.Question) != 1) {
		return nil, errors.New("missing authorized DNS question")
	}
	// Preserve the ordinary handler's FORMERR for empty questions. Count
	// multi-question packets once using their first question.
	if meta == nil || len(msg.Question) == 0 {
		return resolve(nil)
	}
	// Snapshot the incoming question before a plugin can rewrite it.
	q := msg.Question[0]
	e := dnsstats.Event{
		Time: time.Now(), ServerID: h.serverID, Protocol: h.protocol,
		Domain: strings.TrimSuffix(dns.CanonicalName(q.Name), "."),
		Type:   dnsutils.QtypeToString(q.Qtype),
	}
	if e.Domain == "" {
		e.Domain = "."
	}
	if h.doh {
		e.UserID = meta.GetUserID()
		e.Protocol = "DoH"
		switch meta.GetProtocol() {
		case query_context.ProtocolH2:
			e.Protocol = "DoH2"
		case query_context.ProtocolH3:
			e.Protocol = "DoH3"
		}
	}
	stats := h.m.console.Stats()
	var trace *query_context.ResponseTrace
	e.SummaryOnly = !stats.LogEnabled()
	if !e.SummaryOnly {
		trace = new(query_context.ResponseTrace)
		// Capture immutable dimensions only. Losing branches can finish after resolve.
		scope := dnsstats.Scope{ServerID: e.ServerID, UserID: e.UserID, Domain: e.Domain}
		local := *meta
		local.ObserveUpstream = func(start time.Time, address string, elapsed time.Duration, result attempt.Outcome) {
			stats.RecordUpstream(start, scope, address, elapsed, result)
		}
		meta = &local
		e.Details = &dnsstats.LogDetails{IncomingECS: dnsutils.ECSPrefix(msg)}
		if ip := meta.GetClientAddr(); ip.IsValid() {
			e.Details.ClientIP = ip.WithZone("").String()
		}
	}
	response, err := resolve(trace)
	e.Latency = time.Since(e.Time)
	if err != nil || response == nil {
		e.RCode = "SERVFAIL"
	} else {
		e.RCode = dns.RcodeToString[response.Rcode]
		if e.RCode == "" {
			e.RCode = fmt.Sprintf("RCODE%d", response.Rcode)
		}
	}
	if trace != nil {
		e.Details.CacheHit = trace.CacheHit
		e.Details.Forwarded = trace.Forwarded
		e.Details.UpstreamECS = trace.UpstreamECS
		e.Details.Upstreams = trace.Upstreams()
		if err == nil && response != nil {
			e.Details.Answers = logAnswers(response.Answer)
		}
	}
	stats.Record(e)
	return response, err
}

// Snapshot the final answer section, including TTL changes made after a cache
// lookup. Do not retain DNS messages in the asynchronous statistics queue.
func logAnswers(records []dns.RR) []dnsstats.Answer {
	answers := make([]dnsstats.Answer, 0, len(records))
	for _, rr := range records {
		h := rr.Header()
		a := dnsstats.Answer{Name: h.Name, Type: dnsutils.QtypeToString(h.Rrtype), TTL: h.Ttl}
		switch r := rr.(type) {
		case *dns.CNAME:
			a.Value = r.Target
		case *dns.A:
			a.Value = r.A.String()
		case *dns.AAAA:
			if ip := r.AAAA.To16(); ip != nil {
				a.Value = netip.AddrFrom16([16]byte(ip)).String()
			}
		default:
			// Bound large TXT and DNSSEC payloads while keeping each record's TTL.
			a.Value = strings.TrimPrefix(rr.String(), h.String())
			if len(a.Value) > 1024 {
				a.Value = strings.Clone(a.Value[:1024]) + "…"
			}
		}
		answers = append(answers, a)
	}
	return answers
}
