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

package mem_cache

import (
	"sync/atomic"
	"time"

	"github.com/pmkol/mosdns-x/pkg/concurrent_lru"
)

const (
	shardSize              = 64
	defaultCleanerInterval = time.Minute
)

// MemCache is a simple LRU cache that stores values in memory.
// It is safe for concurrent use.
type MemCache struct {
	closed           uint32
	nextVer          atomic.Uint64
	closeCleanerChan chan struct{}
	lru              *concurrent_lru.ShardedLRU[*elem]
}

type elem struct {
	version        uint64
	metadata       any
	v              []byte
	storedTime     time.Time
	expirationTime time.Time
}

// NewMemCache initializes a MemCache.
// The minimum size is 1024.
// cleanerInterval specifies the interval that MemCache scans
// and discards expired values. If cleanerInterval <= 0, a default
// interval will be used.
func NewMemCache(size int, cleanerInterval time.Duration) *MemCache {
	sizePerShard := size / shardSize
	if sizePerShard < 16 {
		sizePerShard = 16
	}

	c := &MemCache{
		closeCleanerChan: make(chan struct{}),
		lru:              concurrent_lru.NewShardedLRU[*elem](shardSize, sizePerShard, nil),
	}
	go c.startCleaner(cleanerInterval)
	return c
}

func (c *MemCache) isClosed() bool {
	return atomic.LoadUint32(&c.closed) != 0
}

// Close closes the cache and its cleaner.
func (c *MemCache) Close() error {
	if atomic.CompareAndSwapUint32(&c.closed, 0, 1) {
		close(c.closeCleanerChan)
	}
	return nil
}

func (c *MemCache) Get(key string) (v []byte, storedTime, expirationTime time.Time) {
	if c.isClosed() {
		return nil, time.Time{}, time.Time{}
	}

	if e, ok := c.lru.Get(key); ok {
		return e.v, e.storedTime, e.expirationTime
	}

	// no such key
	return nil, time.Time{}, time.Time{}
}

func (c *MemCache) Store(key string, v []byte, storedTime, expirationTime time.Time) {
	c.StoreWithMetadata(key, v, storedTime, expirationTime, nil)
}

func (c *MemCache) StoreWithMetadata(key string, v []byte, stored, expiry time.Time, metadata any) {
	if c.isClosed() || !time.Now().Before(expiry) {
		return
	}
	c.lru.Add(key, &elem{v: append([]byte(nil), v...), storedTime: stored, expirationTime: expiry, version: c.nextVer.Add(1), metadata: metadata})
}

type Record struct {
	Key                        string
	Value                      []byte
	StoredTime, ExpirationTime time.Time
	Metadata                   any
	Version                    uint64
}

func (e *elem) record(key string) Record {
	return Record{key, e.v, e.storedTime, e.expirationTime, e.metadata, e.version}
}
func (c *MemCache) StoreForAccess(key string, v []byte, stored, expiration time.Time, metadata any) bool {
	if c.isClosed() || !expiration.After(time.Now()) {
		return false
	}
	copyValue := append([]byte(nil), v...)
	return c.lru.AddOrUpdate(key, func(old *elem, ok bool) (*elem, bool) {
		if c.isClosed() || !time.Now().Before(expiration) {
			return nil, false
		}
		if ok && old.expirationTime.After(expiration) {
			expiration = old.expirationTime
		}
		return &elem{v: copyValue, storedTime: stored, expirationTime: expiration, metadata: metadata, version: c.nextVer.Add(1)}, true
	})
}
func (c *MemCache) PeekRecord(key string) (Record, bool) {
	if !c.isClosed() {
		if e, ok := c.lru.Peek(key); ok && time.Now().Before(e.expirationTime) {
			return e.record(key), true
		}
	}
	return Record{}, false
}
func (c *MemCache) GetRecord(key string) (Record, bool) {
	if !c.isClosed() {
		if e, ok := c.lru.Get(key); ok && time.Now().Before(e.expirationTime) {
			return e.record(key), true
		}
	}
	return Record{}, false
}
func (c *MemCache) Snapshot() []Record {
	var result []Record
	if !c.isClosed() {
		now := time.Now()
		c.lru.Clean(func(key string, e *elem) bool {
			if e.expirationTime.After(now) {
				result = append(result, e.record(key))
			}
			return false
		})
	}
	return result
}
func (c *MemCache) TouchExpiration(key string, expiration time.Time) bool {
	if c.isClosed() {
		return false
	}
	replacement := new(elem)
	return c.lru.ReplaceIf(key, replacement, func(e *elem) bool {
		if c.isClosed() || !time.Now().Before(e.expirationTime) {
			return false
		}
		*replacement = *e
		if expiration.After(e.expirationTime) {
			replacement.expirationTime = expiration
		}
		return true
	})
}
func (c *MemCache) ReplacePreservingExpiration(key string, version uint64, v []byte, stored time.Time, metadata any) bool {
	if c.isClosed() {
		return false
	}
	replacement := &elem{v: append([]byte(nil), v...), storedTime: stored, metadata: metadata}
	return c.lru.ReplaceIf(key, replacement, func(e *elem) bool {
		if c.isClosed() || e.version != version || !time.Now().Before(e.expirationTime) {
			return false
		}
		replacement.expirationTime = e.expirationTime
		replacement.version = c.nextVer.Add(1)
		return true
	})
}

func (c *MemCache) startCleaner(interval time.Duration) {
	if interval <= 0 {
		interval = defaultCleanerInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.closeCleanerChan:
			return
		case <-ticker.C:
			c.lru.Clean(c.cleanFunc())
		}
	}
}

func (c *MemCache) cleanFunc() func(_ string, v *elem) bool {
	now := time.Now()
	return func(_ string, v *elem) bool {
		return v.expirationTime.Before(now)
	}
}

func (c *MemCache) Len() int {
	return c.lru.Len()
}
