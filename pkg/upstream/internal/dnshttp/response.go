package dnshttp

import (
	"errors"
	"io"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/pkg/pool"
)

var ErrResponseTooLarge = errors.New("DNS response exceeds 65535 bytes")

// ReadResponse reads one wire message, including streams without a declared size.
func ReadResponse(r io.Reader, sizeHint int64) (*pool.Buffer, error) {
	if sizeHint > dns.MaxMsgSize {
		return nil, ErrResponseTooLarge
	}
	size := int(sizeHint)
	if size <= 0 {
		size = 2048
	}
	buf := pool.GetBuf(size)
	var used, emptyReads int
	for {
		if used == buf.Cap() {
			next := pool.GetBuf(min(buf.Cap()*2, dns.MaxMsgSize+1))
			copy(next.AllBytes(), buf.AllBytes()[:used])
			buf.Release()
			buf = next
		}
		n, err := r.Read(buf.AllBytes()[used:min(buf.Cap(), dns.MaxMsgSize+1)])
		used += n
		if used > dns.MaxMsgSize {
			buf.Release()
			return nil, ErrResponseTooLarge
		}
		if err == io.EOF {
			buf.SetLen(used)
			return buf, nil
		}
		if err != nil {
			buf.Release()
			return nil, err
		}
		if n == 0 {
			emptyReads++
			if emptyReads >= 100 {
				buf.Release()
				return nil, io.ErrNoProgress
			}
		} else {
			emptyReads = 0
		}
	}
}
