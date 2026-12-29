package executable_seq

import (
	"context"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/query_context"
)

type traceStep func(*query_context.Context)

func TestNestedUpstreamSnapshot(t *testing.T) {
	q := query_context.NewContext(new(dns.Msg), nil)
	q.Trace = new(query_context.ResponseTrace)
	branches, finish := q.ParallelCopies(2)
	nested, finishNested := branches[1].ParallelCopies(2)
	nested[1].Trace.RecordUpstreams([]string{"two:53"})
	branches[0].Trace.RecordUpstreams([]string{"one:53"})
	q.AdoptResponse(branches[0])
	finish()
	nested[0].Trace.RecordUpstreams([]string{"late:53"})
	finishNested()
	require.Equal(t, []string{"one:53", "two:53"}, q.Trace.Upstreams())
}

func (f traceStep) Exec(_ context.Context, q *query_context.Context, _ ExecutableChainNode) error {
	f(q)
	return nil
}

func TestUpstreamSnapshot(t *testing.T) {
	for _, mode := range []string{"parallel", "fallback", "standby-not-started"} {
		t.Run(mode, func(t *testing.T) {
			q := query_context.NewContext(new(dns.Msg), nil)
			q.Trace = new(query_context.ResponseTrace)
			ready, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			primary := WrapExecutable(traceStep(func(a *query_context.Context) {
				a.Trace.RecordUpstreams([]string{"one:53", "shared:53"})
				if mode == "standby-not-started" {
					a.SetResponse(new(dns.Msg))
					return
				}
				close(ready)
				<-release
				a.Trace.RecordUpstreams([]string{"late:53"})
				close(done)
			}))
			secondary := WrapExecutable(traceStep(func(b *query_context.Context) {
				<-ready
				b.Trace.RecordUpstreams([]string{"shared:53", "two:53"})
				b.SetResponse(new(dns.Msg))
				b.Trace.CacheHit = true
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if mode == "parallel" {
				node := ParallelNode{s: []ExecutableChainNode{primary, secondary}, logger: zap.NewNop()}
				require.NoError(t, node.exec(ctx, q))
			} else {
				f := FallbackNode{primary: primary, secondary: secondary, logger: zap.NewNop(), fastFallbackDuration: time.Millisecond}
				if mode == "standby-not-started" {
					f.fastFallbackDuration = time.Hour
				}
				require.NoError(t, f.exec(ctx, q))
			}
			if mode == "standby-not-started" {
				require.Equal(t, []string{"one:53", "shared:53"}, q.Trace.Upstreams())
				return
			}
			close(release)
			<-done
			require.Equal(t, []string{"one:53", "shared:53", "two:53"}, q.Trace.Upstreams())
			require.True(t, q.Trace.CacheHit)
			require.False(t, q.Trace.Forwarded)
			require.Nil(t, q.CopyForReplay().Trace)
			q.Trace.RecordUpstreams([]string{"final:53"})
			require.Equal(t, []string{"final:53"}, q.Trace.Upstreams())
		})
	}
}
