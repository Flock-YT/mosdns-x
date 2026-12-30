package fastforward

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"github.com/pmkol/mosdns-x/pkg/upstream"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
)

func TestLogAddress(t *testing.T) {
	for _, tc := range []struct{ addr, dial, want string }{
		{"1.1.1.1", "", "1.1.1.1:53"},
		{"udpme://1.1.1.1", "127.0.0.1", "1.1.1.1:53"},
		{"tcp://[2606:4700::1111]:8053", "", "[2606:4700::1111]:8053"},
		{"doq://[2606:4700::1111]", "", "[2606:4700::1111]:853"},
		{"tls://dot.example", "", "dot.example:853"},
		{"h3://alice:password@d.example:8443/a-secret?key=b#private", "1.1.1.1", "d.example:8443（1.1.1.1:443）"},
		{"doh://d.example/token", "[2606:4700::1111]:443", "d.example:443（[2606:4700::1111]:443）"},
		{"http://d.example/path", "d.example:80", "d.example:80"},
		{"https://d.example/path?key=private", "2.2.2.2/secret", "d.example:443"},
		{"https://d.example/%xx", "", "未记录"},
	} {
		require.Equal(t, tc.want, upstream.LogAddress(tc.addr, tc.dial))
	}
}

type tracedUpstream struct {
	addr string
	sent chan string
	fail bool
}

func (u tracedUpstream) Address() string { return u.addr }
func (u tracedUpstream) Trusted() bool   { return true }
func (u tracedUpstream) Exchange(_ context.Context, q *dns.Msg) (*dns.Msg, error) {
	u.sent <- u.addr
	if u.fail {
		return nil, errors.New("test failure")
	}
	return new(dns.Msg).SetReply(q), nil
}

func TestDispatchedUpstreams(t *testing.T) {
	for _, mode := range []string{"smart", "parallel", ""} {
		t.Run("mode-"+mode, func(t *testing.T) {
			f, err := newFastForward(coremain.NewBP("test", PluginType, nil, nil), &Args{
				Mode: mode, Upstream: []*UpstreamConfig{{Addr: "https://dns.example/secret?key=private"}, {Addr: "1.1.1.1"}},
			})
			require.NoError(t, err)
			defer f.Close()
			sent := make(chan string, 2)
			want := []string{"dns.example:443", "1.1.1.1:53"}
			for i, address := range want {
				f.upstreamWrappers[i] = tracedUpstream{address, sent, mode == ""}
			}
			q := query_context.NewContext(new(dns.Msg).SetQuestion("example.org.", dns.TypeA), nil)
			q.Trace = new(query_context.ResponseTrace)
			q.Trace.RecordUpstreams([]string{"first.example:53"})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			err = f.exec(ctx, q)
			if mode == "" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			if mode == "smart" {
				want = []string{<-sent}
			} else {
				require.ElementsMatch(t, want, []string{<-sent, <-sent})
			}
			require.Equal(t, want, q.Trace.Upstreams())
		})
	}
}

type delayedUpstream struct {
	started chan struct{}
	wait    bool
}

func (u delayedUpstream) Address() string { return "a:53" }
func (u delayedUpstream) Trusted() bool   { return true }
func (u delayedUpstream) Exchange(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	if u.wait {
		close(u.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	<-u.started
	return new(dns.Msg).SetReply(q), nil
}

func TestParallelAttemptsOutliveWinner(t *testing.T) {
	f, err := newFastForward(coremain.NewBP("test", PluginType, nil, nil), &Args{
		Upstream: []*UpstreamConfig{{Addr: "https://test.example/secret"}, {Addr: "https://test.example/secret"}},
	})
	require.NoError(t, err)
	defer f.Close()
	require.Equal(t, "test.example:443", f.upstreamWrappers[0].Address())
	started := make(chan struct{})
	f.upstreamWrappers[0] = delayedUpstream{started, true}
	f.upstreamWrappers[1] = delayedUpstream{started, false}
	results := make(chan attempt.Outcome, 2)
	meta := &query_context.RequestMeta{ObserveUpstream: func(_ time.Time, _ string, _ time.Duration, outcome attempt.Outcome) { results <- outcome }}
	q := query_context.NewContext(new(dns.Msg).SetQuestion("example.org.", dns.TypeA), meta)
	q.Trace = new(query_context.ResponseTrace)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	require.NoError(t, f.exec(ctx, q))
	cancel()
	for _, want := range []attempt.Outcome{attempt.Success, attempt.Canceled} {
		select {
		case result := <-results:
			require.Equal(t, want, result)
		case <-time.After(time.Second):
			t.Fatal("missing attempt")
		}
	}
	require.Equal(t, []string{"test.example:443"}, q.Trace.Upstreams())
}
