package fastforward

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/plugin/executable/ecs"
)

func TestForwardTraceMatchesUpstreamECS(t *testing.T) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	require.NoError(t, err)
	received := make(chan string, 2)
	server := &dns.Server{PacketConn: conn, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		received <- dnsutils.ECSPrefix(q)
		_ = w.WriteMsg(new(dns.Msg).SetReply(q))
	})}
	go server.ActivateAndServe()
	defer server.Shutdown()
	f, err := newFastForward(coremain.NewBP("test", PluginType, nil, nil), &Args{
		Upstream: []*UpstreamConfig{{Addr: conn.LocalAddr().String()}},
	})
	require.NoError(t, err)
	defer f.Close()
	rewrite, err := ecs.Init(coremain.NewBP("rewrite", ecs.PluginType, nil, nil), &ecs.Args{
		IPv6: "2001:db8:1234:abcd::1", Mask6: 56, ForceOverwrite: true,
	})
	require.NoError(t, err)
	q := new(dns.Msg).SetQuestion("test.example.", dns.TypeAAAA).SetEdns0(1232, false)
	dnsutils.AddECS(q.IsEdns0(), dnsutils.NewEDNS0Subnet(net.ParseIP("192.0.2.129"), 25, false), true)
	qCtx := query_context.NewContext(q, nil)
	qCtx.Trace = new(query_context.ResponseTrace)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	require.NoError(t, rewrite.(coremain.ExecutablePlugin).Exec(ctx, qCtx, executable_seq.WrapExecutable(f)))
	require.Equal(t, "192.0.2.128/25", dnsutils.ECSPrefix(qCtx.OriginalQuery()))
	require.Equal(t, "2001:db8:1234:ab00::/56", <-received)
	require.True(t, qCtx.Trace.Forwarded)
	require.Equal(t, []string{conn.LocalAddr().String()}, qCtx.Trace.Upstreams())
	require.Equal(t, "2001:db8:1234:ab00::/56", qCtx.Trace.UpstreamECS)

	// A later forward without ECS must replace the previous trace.
	dnsutils.RemoveMsgECS(qCtx.Q())
	require.NoError(t, f.exec(ctx, qCtx))
	require.Empty(t, <-received)
	require.True(t, qCtx.Trace.Forwarded)
	require.Empty(t, qCtx.Trace.UpstreamECS)
}
