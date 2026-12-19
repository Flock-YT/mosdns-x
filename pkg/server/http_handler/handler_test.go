package http_handler

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"
)

func TestCompleteQuestion(t *testing.T) {
	for _, name := range []string{".", "www.example."} {
		q := new(dns.Msg).SetQuestion(name, dns.TypeA)
		wire, err := q.Pack()
		require.NoError(t, err)
		for end := range len(wire) {
			require.False(t, completeQuestion(wire[:end]), "%q truncated at byte %d", name, end)
		}
		require.True(t, completeQuestion(wire))
		q.SetEdns0(1232, true)
		wire, err = q.Pack()
		require.NoError(t, err)
		require.True(t, completeQuestion(wire))
		q.Question = append(q.Question, q.Question[0])
		wire, err = q.Pack()
		require.NoError(t, err)
		require.False(t, completeQuestion(wire))
	}
}

type postQuery struct {
	Request
	wire []byte
}

func (q postQuery) Method() string      { return http.MethodPost }
func (q postQuery) Body() io.ReadCloser { return io.NopCloser(bytes.NewReader(q.wire)) }
func (q postQuery) Header() Header {
	return http.Header{"Content-Type": {"application/dns-message"}}
}

type recorder struct{ *httptest.ResponseRecorder }

func (w recorder) Header() Header { return w.ResponseRecorder.Header() }

func TestUnprotectedQueryKeepsLegacyUnpackBehavior(t *testing.T) {
	q := new(dns.Msg).SetQuestion("www.example.", dns.TypeA)
	wire, err := q.Pack()
	require.NoError(t, err)
	h := new(Handler)
	for _, missing := range []int{2, 4} {
		r := postQuery{wire: wire[:len(wire)-missing]}
		want := new(dns.Msg)
		require.NoError(t, want.Unpack(r.wire))
		got, err := h.readQuery(recorder{httptest.NewRecorder()}, r)
		require.NoError(t, err)
		require.Equal(t, want.Question, got.Question)
	}
}
