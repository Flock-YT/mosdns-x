// Package attempt observes DNS exchanges, independently of which response wins.
package attempt

import (
	"context"
	"errors"
	"time"

	"github.com/miekg/dns"
)

type Outcome byte

const (
	Success Outcome = iota
	Failure
	Canceled
)

// Observer may be called concurrently and after the client has received a reply.
type Observer func(start time.Time, address string, elapsed time.Duration, result Outcome)

type key struct{}

// One tracker per exchange. Only the goroutine performing the exchange
// advances it, including any synchronous retries made by the transport.
type tracker struct {
	observe Observer
	address string
	start   time.Time
}

func Exchange(ctx context.Context, observe Observer, address string, send func(context.Context, *dns.Msg) (*dns.Msg, error), q *dns.Msg) (*dns.Msg, error) {
	if observe == nil {
		return send(ctx, q)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	t := &tracker{observe, address, time.Now()}
	r, err := send(context.WithValue(ctx, key{}, t), q)
	t.finish(r, err)
	return r, err
}

// Retry closes the previous attempt only when another exchange starts.
func Retry(ctx context.Context, response *dns.Msg, err error) {
	if t, ok := ctx.Value(key{}).(*tracker); ok {
		t.finish(response, err)
		t.start = time.Now()
	}
}

func (t *tracker) finish(r *dns.Msg, err error) {
	outcome := Failure
	switch {
	case errors.Is(err, context.Canceled):
		outcome = Canceled
	case err == nil && r != nil && (r.Rcode == dns.RcodeSuccess || r.Rcode == dns.RcodeNameError):
		outcome = Success
	}
	t.observe(t.start, t.address, time.Since(t.start), outcome)
}
