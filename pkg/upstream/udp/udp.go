/*
 * Copyright (C) 2020-2025, pmkol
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

package udp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/pool"
	"github.com/pmkol/mosdns-x/pkg/upstream/attempt"
	"github.com/pmkol/mosdns-x/pkg/upstream/transport"
)

const (
	defaultBufSize = 4096
	pendingTTL     = 10 * time.Second
)

var bufPool = sync.Pool{
	New: func() interface{} {
		return make([]byte, defaultBufSize)
	},
}

type udpSession struct{ conn net.Conn }
type pendingEntry struct {
	session    *udpSession
	id         uint16
	prev, next *pendingEntry
	ch         chan *dns.Msg
	deadline   time.Time
}

type Upstream struct {
	dialFunc     func(ctx context.Context) (net.Conn, error)
	tcpTransport *transport.Transport

	mu         sync.Mutex
	session    *udpSession
	connecting int32
	connDone   chan struct{}

	pendingMu                sync.Mutex
	pendingHead, pendingTail *pendingEntry
	pending                  map[uint16]*pendingEntry
	wakeup                   chan struct{}

	writeMu sync.Mutex
	rr      uint32
	closed  int32
}

func NewUDPUpstream(dialFunc func(ctx context.Context) (net.Conn, error), tcpTransport *transport.Transport) (*Upstream, error) {
	if dialFunc == nil {
		return nil, errors.New("dialFunc required")
	}
	u := &Upstream{
		dialFunc:     dialFunc,
		tcpTransport: tcpTransport,
		pending:      make(map[uint16]*pendingEntry),
		wakeup:       make(chan struct{}, 1),
	}
	go u.pendingJanitor()
	return u, nil
}

func (u *Upstream) Close() error {
	if !atomic.CompareAndSwapInt32(&u.closed, 0, 1) {
		return nil
	}

	u.mu.Lock()
	session := u.session
	u.session = nil
	u.mu.Unlock()
	if session != nil {
		u.handleConnClosed(session, nil)
	}
	u.wakeJanitor()
	if u.tcpTransport != nil {
		return u.tcpTransport.Close()
	}
	return nil
}
func (u *Upstream) wakeJanitor() {
	select {
	case u.wakeup <- struct{}{}:
	default:
	}
}
func (u *Upstream) ensureConn(ctx context.Context) (result error) {
	for {
		u.mu.Lock()
		if atomic.LoadInt32(&u.closed) == 1 {
			u.mu.Unlock()
			return errors.New("udp upstream closed")
		}
		if u.session != nil {
			u.mu.Unlock()
			return nil
		}
		if atomic.CompareAndSwapInt32(&u.connecting, 0, 1) {
			u.connDone = make(chan struct{})
			done := u.connDone
			u.mu.Unlock()

			defer func() {
				u.mu.Lock()
				atomic.StoreInt32(&u.connecting, 0)
				select {
				case <-done:
				default:
					close(done)
				}
				u.mu.Unlock()
			}()

			var conn net.Conn
			var err error

			defer func() {
				if r := recover(); r != nil {
					result = fmt.Errorf("dial panic: %v", r)
				}
			}()

			conn, err = u.dialFunc(ctx)
			if err != nil {
				return err
			}

			u.mu.Lock()
			if atomic.LoadInt32(&u.closed) == 1 {
				_ = conn.Close()
				u.mu.Unlock()
				return errors.New("udp upstream closed")
			}
			session := &udpSession{conn: conn}
			u.session = session
			u.mu.Unlock()

			go u.reader(session)
			return nil
		}
		done := u.connDone
		u.mu.Unlock()

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
}

func (u *Upstream) reader(session *udpSession) {
	conn := session.conn
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("udp upstream reader panic: %v\n", r)
			u.handleConnClosed(session, fmt.Errorf("reader panic: %v", r))
		}
	}()

	b := bufPool.Get().([]byte)
	defer bufPool.Put(b)

	for {
		if atomic.LoadInt32(&u.closed) == 1 {
			return
		}

		n, err := conn.Read(b)
		if err != nil {
			u.handleConnClosed(session, err)
			return
		}

		if n > 0 {
			msg := new(dns.Msg)
			if err := msg.Unpack(b[:n]); err == nil {
				u.removePendingAndNotify(session, msg.Id, msg)
			}
		}
	}
}

func (u *Upstream) handleConnClosed(session *udpSession, _ error) {
	u.mu.Lock()
	if u.session == session {
		u.session = nil
	}
	u.mu.Unlock()
	_ = session.conn.Close()
	u.pendingMu.Lock()
	for _, e := range u.pending {
		if e.session == session {
			u.unlink(e)
			e.ch <- nil
		}
	}
	u.pendingMu.Unlock()
	u.wakeJanitor()
}
func (u *Upstream) unlink(e *pendingEntry) {
	if e.prev != nil {
		e.prev.next = e.next
	} else {
		u.pendingHead = e.next
	}
	if e.next != nil {
		e.next.prev = e.prev
	} else {
		u.pendingTail = e.prev
	}
	delete(u.pending, e.id)
	e.prev = nil
	e.next = nil
}
func (u *Upstream) removePendingAndNotify(s *udpSession, id uint16, msg *dns.Msg) {
	u.pendingMu.Lock()
	defer u.pendingMu.Unlock()
	if e := u.pending[id]; e != nil && e.session == s {
		u.unlink(e)
		e.ch <- msg
	}
}
func (u *Upstream) claimID() (uint16, *pendingEntry, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	s := u.session
	if atomic.LoadInt32(&u.closed) != 0 {
		return 0, nil, errors.New("udp upstream closed")
	}
	if s == nil {
		return 0, nil, errors.New("udp connection closed")
	}
	u.pendingMu.Lock()
	defer u.pendingMu.Unlock()
	if len(u.pending) < 65536 {
		for range 65536 {
			u.rr++
			id := uint16(u.rr)
			if u.pending[id] != nil {
				continue
			}
			e := &pendingEntry{id: id, session: s, deadline: time.Now().Add(pendingTTL), ch: make(chan *dns.Msg, 1), prev: u.pendingTail}
			if u.pendingTail != nil {
				u.pendingTail.next = e
			} else {
				u.pendingHead = e
				u.wakeJanitor()
			}
			u.pendingTail = e
			u.pending[id] = e
			return id, e, nil
		}
	}
	return 0, nil, errors.New("no free dns id available")
}
func (u *Upstream) unclaimID(id uint16, expected *pendingEntry) {
	u.pendingMu.Lock()
	defer u.pendingMu.Unlock()
	if u.pending[id] == expected {
		u.unlink(expected)
	}
}
func packUDPQuery(q *dns.Msg, id uint16) ([]byte, *pool.Buffer, error) {
	cq := *q
	cq.Id = id
	compress := cq.Compress
	cq.Compress = false
	size := cq.Len()
	cq.Compress = compress
	buf := pool.GetBuf(size)
	wire, err := dnsutils.PackMsg(&cq, buf.Bytes())
	if err != nil {
		buf.Release()
		return nil, nil, err
	}
	return wire, buf, nil
}
func (u *Upstream) ExchangeContext(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	if atomic.LoadInt32(&u.closed) == 1 {
		return nil, errors.New("udp upstream closed")
	}

	origID := q.Id
	if err := u.ensureConn(ctx); err != nil {
		return nil, err
	}

	id, entry, err := u.claimID()
	if err != nil {
		return nil, err
	}
	defer u.unclaimID(id, entry)
	conn := entry.session.conn
	wire, buf, err := packUDPQuery(q, id)
	if err != nil {
		u.handleConnClosed(entry.session, err)
		return nil, err
	}
	defer buf.Release()
	u.writeMu.Lock()
	var dlSet bool
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetWriteDeadline(dl)
		dlSet = true
	}
	_, err = conn.Write(wire)
	if dlSet {
		_ = conn.SetWriteDeadline(time.Time{})
	}
	u.writeMu.Unlock()

	if err != nil {
		u.handleConnClosed(entry.session, err)
		return nil, err
	}

	select {
	case resp := <-entry.ch:
		if resp == nil {
			return nil, errors.New("connection closed or read error")
		}
		if resp.Truncated {
			if u.tcpTransport == nil {
				return nil, errors.New("truncated response but tcpTransport is nil")
			}
			attempt.Retry(ctx, resp, nil)
			resp, err := u.tcpTransport.ExchangeContext(ctx, q)
			if err != nil {
				return nil, err
			}
			resp.Id = origID
			return resp, nil
		}
		resp.Id = origID
		return resp, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (u *Upstream) pendingJanitor() {
	var timer *time.Timer
	for {
		if atomic.LoadInt32(&u.closed) == 1 {
			if timer != nil {
				timer.Stop()
			}
			return
		}

		var nextDeadline time.Time
		u.pendingMu.Lock()
		nextDeadline = u.expirePendingLocked(time.Now())
		u.pendingMu.Unlock()

		var ch <-chan time.Time
		if !nextDeadline.IsZero() {
			wait := time.Until(nextDeadline)
			if wait < 0 {
				wait = 0
			}
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(wait)
			}
			ch = timer.C
		}

		select {
		case <-u.wakeup:
		case <-ch:
		}
	}
}

func (u *Upstream) expirePendingLocked(now time.Time) time.Time {
	for u.pendingHead != nil {
		e := u.pendingHead
		if e.deadline.After(now) {
			return e.deadline
		}
		u.unlink(e)
		e.ch <- nil
	}
	return time.Time{}
}

type UpstreamPool struct {
	upstreams []*Upstream
	next      uint32
}

func NewUpstreamPool(dialFunc func(ctx context.Context) (net.Conn, error), tcpTransport *transport.Transport) (*UpstreamPool, error) {
	num := runtime.NumCPU() * 2
	pool := &UpstreamPool{
		upstreams: make([]*Upstream, num),
	}
	for i := 0; i < num; i++ {
		u, err := NewUDPUpstream(dialFunc, tcpTransport)
		if err != nil {
			for j := 0; j < i; j++ {
				_ = pool.upstreams[j].Close()
			}
			return nil, err
		}
		pool.upstreams[i] = u
	}
	return pool, nil
}

func (p *UpstreamPool) ExchangeContext(ctx context.Context, q *dns.Msg) (*dns.Msg, error) {
	i := atomic.AddUint32(&p.next, 1)
	u := p.upstreams[i%uint32(len(p.upstreams))]
	return u.ExchangeContext(ctx, q)
}

func (p *UpstreamPool) Close() error {
	var firstErr error
	for _, u := range p.upstreams {
		if err := u.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
