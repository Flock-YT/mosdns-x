package dnsutils

import (
	"github.com/miekg/dns"
	"slices"
	"sync"
)

var packOPTPool = sync.Pool{New: func() any { return new(dns.OPT) }}

// PackMsg isolates the OPT header that PackBuffer updates during serialization.
func PackMsg(m *dns.Msg, buf []byte) ([]byte, error) {
	msg := *m
	if m.Rcode < 0 || m.Rcode > 0xfff {
		return msg.PackBuffer(buf)
	}
	opt := m.IsEdns0()
	if opt == nil {
		return msg.PackBuffer(buf)
	}
	privateOPT := packOPTPool.Get().(*dns.OPT)
	*privateOPT = *opt
	defer func() { *privateOPT = dns.OPT{}; packOPTPool.Put(privateOPT) }()
	var oneExtra [1]dns.RR
	if len(msg.Extra) == 1 {
		msg.Extra = oneExtra[:]
		msg.Extra[0] = privateOPT
	} else {
		msg.Extra = slices.Clone(msg.Extra)
		for i, rr := range msg.Extra {
			if rr == opt {
				msg.Extra[i] = privateOPT
			}
		}
	}
	return msg.PackBuffer(buf)
}
