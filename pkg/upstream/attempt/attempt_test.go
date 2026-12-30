package attempt

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
)

func TestExchange(t *testing.T) {
	for _, tc := range []struct {
		rcode int
		err   error
		want  Outcome
	}{
		{dns.RcodeSuccess, nil, Success}, {dns.RcodeNameError, nil, Success},
		{dns.RcodeServerFailure, nil, Failure}, {dns.RcodeRefused, nil, Failure},
		{-1, nil, Failure}, {-1, context.DeadlineExceeded, Failure}, {-1, errors.New("network"), Failure},
		{-1, fmt.Errorf("client: %w", context.Canceled), Canceled},
	} {
		var got []Outcome
		observe := func(_ time.Time, address string, elapsed time.Duration, result Outcome) {
			require.Equal(t, "dns:53", address)
			require.GreaterOrEqual(t, elapsed, time.Duration(0))
			got = append(got, result)
		}
		send := func(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
			Retry(ctx, nil, errors.New("first exchange failed"))
			if tc.rcode < 0 {
				return nil, tc.err
			}
			return &dns.Msg{MsgHdr: dns.MsgHdr{Rcode: tc.rcode}}, nil
		}
		_, err := Exchange(t.Context(), observe, "dns:53", send, nil)
		require.Equal(t, tc.err, err)
		require.Equal(t, []Outcome{Failure, tc.want}, got)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = Exchange(ctx, observe, "dns:53", send, nil)
		require.ErrorIs(t, err, context.Canceled)
		require.Len(t, got, 2)
	}
}
