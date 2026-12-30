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

package query_context

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"go.uber.org/zap"

	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
)

const (
	ProtocolUDP   = "udp"
	ProtocolTCP   = "tcp"
	ProtocolTLS   = "tls"
	ProtocolQUIC  = "quic"
	ProtocolHTTP  = "http"
	ProtocolHTTPS = "https"
	ProtocolH2    = "h2"
	ProtocolH3    = "h3"
)

// RequestMeta represents some metadata about the request.
type RequestMeta struct {
	ObserveUpstream attempt.Observer
	// ClientAddr contains the client ip address.
	// It might be zero/invalid.
	clientAddr netip.Addr

	serverName string

	protocol string

	// Stable identifier only. The HTTPS access token never enters a plugin.
	userID string
}

func (m *RequestMeta) SetUserID(id string) { m.userID = id }
func (m *RequestMeta) GetUserID() string   { return m.userID }

func NewRequestMeta(addr netip.Addr) *RequestMeta {
	meta := new(RequestMeta)
	meta.SetClientAddr(addr)
	return meta
}

// OriginalQuery returns the copied original query msg a that created the Context.
// It always returns a non-nil msg.
// The returned msg SHOULD NOT be modified.
func (m *RequestMeta) SetClientAddr(addr netip.Addr) {
	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	m.clientAddr = addr
}

func (m *RequestMeta) SetProtocol(protocol string) {
	m.protocol = protocol
}

func (m *RequestMeta) SetServerName(serverName string) {
	m.serverName = serverName
}

func (m *RequestMeta) GetClientAddr() netip.Addr {
	return m.clientAddr
}

func (m *RequestMeta) GetProtocol() string {
	return m.protocol
}

func (m *RequestMeta) GetServerName() string {
	return m.serverName
}

// ResponseTrace tracks the selected response's ECS and cache status, plus
// the upstreams dispatched by concurrent branches. Excludes background refreshes.
type ResponseTrace struct {
	Forwarded   bool
	UpstreamECS string
	CacheHit    bool
	upstreams   []string
	report      func([]string)
}

// RecordUpstreams replaces the previous serial hop. The supplied slice is
// immutable and may be shared with other queries using the same forwarder.
func (t *ResponseTrace) RecordUpstreams(addresses []string) {
	t.upstreams = addresses
	if t.report != nil {
		t.report(addresses)
	}
}

func (t *ResponseTrace) Upstreams() []string { return slices.Clone(t.upstreams) }

// ParallelCopies records dispatches before the branches finish. The winning
// response still owns ECS and cache status. Closing the group freezes the
// snapshot without waiting for slow or deferred branches.
func (ctx *Context) ParallelCopies(n int) ([]*Context, func()) {
	branches := make([]*Context, n)
	for i := range branches {
		branches[i] = ctx.Copy()
	}
	if ctx.Trace == nil {
		return branches, func() {}
	}
	parent := ctx.Trace.report
	var mu sync.Mutex
	slots := make([][]string, n)
	merge := func() []string {
		var merged []string
		for _, group := range slots {
			for _, addr := range group {
				if !slices.Contains(merged, addr) {
					merged = append(merged, addr)
				}
			}
		}
		return merged
	}
	for i, branch := range branches {
		branch.Trace.report = func(addresses []string) {
			mu.Lock()
			defer mu.Unlock()
			if slots == nil {
				return
			}
			slots[i] = addresses
			// A nested group can still be running when its parent returns.
			if parent != nil {
				parent(merge())
			}
		}
	}
	return branches, func() {
		mu.Lock()
		defer mu.Unlock()
		if merged := merge(); len(merged) > 0 {
			ctx.Trace.upstreams = merged
		}
		slots = nil
		ctx.Trace.report = parent
	}
}

// Context is a query context that pass through plugins
// A Context will always have a non-nil Q.
// Context MUST be created using NewContext.
// All Context funcs are not safe for concurrent use.
type Context struct {
	// init at beginning
	startTime     time.Time // when this Context was created
	q             *dns.Msg
	originalQuery *dns.Msg
	id            uint32 // additional uint to distinguish duplicated msg
	reqMeta       *RequestMeta
	requestTag    string
	replay        bool
	queryTimeout  time.Duration

	Trace *ResponseTrace
	r     *dns.Msg
	marks map[uint]struct{}
}

var (
	contextUid      uint32
	zeroRequestMeta = &RequestMeta{}
)

// NewContext creates a new query Context.
// q is the query dns msg. It cannot be nil, or NewContext will panic.
// meta can be nil.
func NewContext(q *dns.Msg, meta *RequestMeta) *Context {
	if q == nil {
		panic("handler: query msg is nil")
	}

	if meta == nil {
		meta = zeroRequestMeta
	}

	ctx := &Context{
		q:             q,
		originalQuery: q.Copy(),
		reqMeta:       meta,
		id:            atomic.AddUint32(&contextUid, 1),
		startTime:     time.Now(),
	}

	return ctx
}

// String returns a short summery of its query.
func (ctx *Context) String() string {
	var question string
	var clientAddr string

	if len(ctx.q.Question) >= 1 {
		q := ctx.q.Question[0]
		question = fmt.Sprintf("%s %s %s", q.Name, dnsutils.QclassToString(q.Qclass), dnsutils.QtypeToString(q.Qtype))
	} else {
		question = "empty question"
	}
	if ctx.reqMeta.clientAddr.IsValid() {
		clientAddr = ctx.reqMeta.clientAddr.String()
	} else {
		clientAddr = "unknown client"
	}

	return fmt.Sprintf("%s %d %d %s", question, ctx.q.Id, ctx.id, clientAddr)
}

// Q returns the query msg. It always returns a non-nil msg.
func (ctx *Context) Q() *dns.Msg {
	return ctx.q
}

// OriginalQuery returns the copied original query msg a that created the Context.
// It always returns a non-nil msg.
// The returned msg SHOULD NOT be modified.
func (ctx *Context) OriginalQuery() *dns.Msg {
	return ctx.originalQuery
}

// ReqMeta returns the request metadata. It always returns a non-nil RequestMeta.
// The returned *RequestMeta is a reference shared by all ReqMeta.
// Caller must not modify it.
func (ctx *Context) ReqMeta() *RequestMeta {
	return ctx.reqMeta
}

// R returns the response. It might be nil.
func (ctx *Context) R() *dns.Msg {
	return ctx.r
}

// SetResponse stores the response r to the context.
// Note: It just stores the pointer of r. So the caller
// shouldn't modify or read r after the call.
func (ctx *Context) SetResponse(r *dns.Msg) {
	ctx.r = r
	if ctx.Trace != nil {
		ctx.Trace.CacheHit = false
	}
}

// AdoptResponse takes the winning branch's response without replacing the query.
func (ctx *Context) AdoptResponse(branch *Context) {
	ctx.r = branch.r
	ctx.Trace = branch.Trace
}

// Id returns the Context id.
// Note: This id is not the dns msg id.
// It's a unique uint32 growing with the number of query.
func (ctx *Context) Id() uint32 {
	return ctx.id
}

// StartTime returns the time when the Context was created.
func (ctx *Context) StartTime() time.Time {
	return ctx.startTime
}

// QueryTimeout returns the per-query deadline interval used for replay.
func (ctx *Context) QueryTimeout() time.Duration {
	if ctx.queryTimeout > 0 {
		return ctx.queryTimeout
	}
	return 5 * time.Second
}

func (ctx *Context) SetQueryTimeout(timeout time.Duration) { ctx.queryTimeout = timeout }
func (ctx *Context) IsReplay() bool                        { return ctx.replay }
func (ctx *Context) ClearRequestTag()                      { ctx.requestTag = "" }
func (ctx *Context) SetRequestTag(tag string)              { ctx.requestTag = tag }
func (ctx *Context) GetRequestTag() string                 { return ctx.requestTag }
func (ctx *Context) HasRequestTag() bool                   { return ctx.requestTag != "" }

// CopyForReplay starts an independent query from the current request state.
func (ctx *Context) CopyForReplay() *Context {
	meta := *ctx.reqMeta
	replay := &Context{startTime: time.Now(), q: copyReplayMsg(ctx.q), originalQuery: copyReplayMsg(ctx.originalQuery), id: atomic.AddUint32(&contextUid, 1), reqMeta: &meta, requestTag: ctx.requestTag, replay: true, queryTimeout: ctx.queryTimeout}
	for m := range ctx.marks {
		replay.AddMark(m)
	}
	return replay
}

func copyReplayMsg(msg *dns.Msg) *dns.Msg {
	clone := msg.Copy()
	// These EDNS option implementations share their backing slices after Copy.
	for _, section := range [][]dns.RR{clone.Answer, clone.Ns, clone.Extra} {
		for _, rr := range section {
			opt, ok := rr.(*dns.OPT)
			if !ok {
				continue
			}
			for _, option := range opt.Option {
				switch e := option.(type) {
				case *dns.EDNS0_SUBNET:
					e.Address = slices.Clone(e.Address)
				case *dns.EDNS0_DAU:
					e.AlgCode = slices.Clone(e.AlgCode)
				case *dns.EDNS0_DHU:
					e.AlgCode = slices.Clone(e.AlgCode)
				case *dns.EDNS0_N3U:
					e.AlgCode = slices.Clone(e.AlgCode)
				}
			}
		}
	}
	return clone
}

// InfoField returns a zap.Field.
// Just for convenience.
func (ctx *Context) InfoField() zap.Field {
	return zap.Stringer("query", ctx)
}

// Copy deep copies this Context.
func (ctx *Context) Copy() *Context {
	newCtx := new(Context)
	ctx.CopyTo(newCtx)
	return newCtx
}

// CopyTo deep copies this Context to d.
func (ctx *Context) CopyTo(d *Context) *Context {
	d.startTime = ctx.startTime
	d.q = ctx.q.Copy()
	d.originalQuery = ctx.originalQuery
	d.reqMeta = ctx.reqMeta
	d.id = ctx.id
	d.requestTag = ctx.requestTag
	d.replay = ctx.replay
	d.queryTimeout = ctx.queryTimeout
	d.Trace = nil
	if ctx.Trace != nil {
		trace := *ctx.Trace
		d.Trace = &trace
	}

	if r := ctx.r; r != nil {
		d.r = r.Copy()
	}
	for m := range ctx.marks {
		d.AddMark(m)
	}
	return d
}

// AddMark adds mark m to this Context.
func (ctx *Context) AddMark(m uint) {
	if ctx.marks == nil {
		ctx.marks = make(map[uint]struct{})
	}
	ctx.marks[m] = struct{}{}
}

// HasMark reports whether this Context has mark m.
func (ctx *Context) HasMark(m uint) bool {
	_, ok := ctx.marks[m]
	return ok
}

var allocatedMark struct {
	sync.Mutex
	u uint
}

var errMarkOverflowed = errors.New("too many allocated marks")

func AllocateMark() (uint, error) {
	allocatedMark.Lock()
	defer allocatedMark.Unlock()
	m := allocatedMark.u + 1
	if m == 0 {
		return 0, errMarkOverflowed
	}
	allocatedMark.u++
	return m, nil
}
