package dnsstats

import (
	"bytes"
	"crypto/sha256"

	bolt "go.etcd.io/bbolt"
)

// One secondary bucket per log segment, keyed by dimension, a fixed-size
// prefix of its digest, then the original sortable cursor. This bounds key
// size even for long labels. Always recheck the full value on the primary row.
var logIndexBucket = []byte("log-lookup-v1")

const (
	byServer byte = iota
	byUser
	byDomain
)

const logPrefixSize = 9

func logPrefix(kind byte, value string) [logPrefixSize]byte {
	var prefix [logPrefixSize]byte
	prefix[0] = kind
	h := sha256.Sum256([]byte(value))
	copy(prefix[1:], h[:8])
	return prefix
}

// The high-water sequence detects records appended by older versions. Never
// use or extend a partial index, even after a rollback and re-upgrade.
func logIndex(b *bolt.Bucket) *bolt.Bucket {
	idx := b.Tx().Bucket(logIndexBucket)
	if idx != nil && idx.Sequence() == b.Sequence() {
		return idx
	}
	return nil
}

func prepareLogIndex(b *bolt.Bucket) (*bolt.Bucket, error) {
	if b.Sequence() == 0 {
		return b.Tx().CreateBucketIfNotExists(logIndexBucket)
	}
	return logIndex(b), nil
}

func addLogIndex(idx *bolt.Bucket, key []byte, e Event) error {
	var lookup [logPrefixSize + logKeySize]byte
	copy(lookup[logPrefixSize:], key)
	for kind, value := range [...]string{e.ServerID, e.UserID, e.Domain} {
		if value != "" {
			prefix := logPrefix(byte(kind), value)
			copy(lookup[:], prefix[:])
			if err := idx.Put(lookup[:], nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f filter) logPrefix() []byte {
	var prefix [logPrefixSize]byte
	switch {
	case f.exact && f.domain != "":
		prefix = logPrefix(byDomain, f.domain)
	case f.user != "":
		prefix = logPrefix(byUser, f.user)
	case f.server != "":
		prefix = logPrefix(byServer, f.server)
	default:
		return nil
	}
	return prefix[:]
}

type logCursor struct {
	primary    *bolt.Bucket
	cursor     *bolt.Cursor
	prefix, lo []byte
	atEnd      bool
}

// Seek to the exclusive upper bound, then iterate backwards on either the
// original time key or the selected dimension + time key.
func newLogCursor(b *bolt.Bucket, prefix, lo, hi []byte) logCursor {
	c := logCursor{primary: b, cursor: b.Cursor(), lo: lo}
	if len(prefix) != 0 {
		if idx := logIndex(b); idx != nil {
			c.cursor, c.prefix = idx.Cursor(), prefix
			hi = append(bytes.Clone(prefix), hi...)
		}
	}
	k, _ := c.cursor.Seek(hi)
	c.atEnd = k == nil
	return c
}

func (c *logCursor) prev() (key, value []byte, err error) {
	var k, v []byte
	if c.atEnd {
		k, v = c.cursor.Last()
		c.atEnd = false
	} else {
		k, v = c.cursor.Prev()
	}
	if k == nil || len(c.prefix) > 0 && !bytes.HasPrefix(k, c.prefix) {
		return nil, nil, nil
	}
	k = k[len(c.prefix):]
	if bytes.Compare(k, c.lo) < 0 {
		return nil, nil, nil
	}
	if len(k) != logKeySize {
		return nil, nil, errCorrupt
	}
	if len(c.prefix) > 0 {
		v = c.primary.Get(k)
	}
	return k, v, nil
}
