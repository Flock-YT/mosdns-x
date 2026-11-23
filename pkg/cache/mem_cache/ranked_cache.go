package mem_cache

import (
	"math/rand"
	"sync"
	"time"
)

// The implicit treap keeps lookup, reordering and rank selection logarithmic.
type rankNode struct {
	key                 string
	entry               Record
	left, right, parent *rankNode
	priority            uint64
	size, eligible      int
	lastAccess          time.Time
	hits                uint32
	latency             time.Duration
}

func rankSize(n *rankNode) int {
	if n == nil {
		return 0
	}
	return n.size
}
func rankEligible(n *rankNode) int {
	if n == nil {
		return 0
	}
	return n.eligible
}
func rankFix(n *rankNode) {
	n.size = 1 + rankSize(n.left) + rankSize(n.right)
	n.eligible = rankEligible(n.left) + rankEligible(n.right)
	if n.hits >= 2 {
		n.eligible++
	}
	if n.left != nil {
		n.left.parent = n
	}
	if n.right != nil {
		n.right.parent = n
	}
}
func rankEligiblePrefix(n *rankNode, count int) int {
	if n == nil || count <= 0 {
		return 0
	}
	if count >= n.size {
		return n.eligible
	}
	left := rankSize(n.left)
	if count <= left {
		return rankEligiblePrefix(n.left, count)
	}
	result := rankEligible(n.left)
	if n.hits >= 2 {
		result++
	}
	return result + rankEligiblePrefix(n.right, count-left-1)
}
func rankMerge(a, b *rankNode) *rankNode {
	if a == nil {
		if b != nil {
			b.parent = nil
		}
		return b
	}
	if b == nil {
		a.parent = nil
		return a
	}
	if a.priority > b.priority {
		a.right = rankMerge(a.right, b)
		rankFix(a)
		a.parent = nil
		return a
	}
	b.left = rankMerge(a, b.left)
	rankFix(b)
	b.parent = nil
	return b
}
func rankSplit(n *rankNode, i int) (*rankNode, *rankNode) {
	if n == nil {
		return nil, nil
	}
	if i <= rankSize(n.left) {
		a, b := rankSplit(n.left, i)
		n.left = b
		rankFix(n)
		n.parent = nil
		return a, n
	}
	a, b := rankSplit(n.right, i-rankSize(n.left)-1)
	n.right = a
	rankFix(n)
	n.parent = nil
	return n, b
}
func rankAt(n *rankNode, i int) *rankNode {
	for n != nil {
		left := rankSize(n.left)
		if left == i {
			return n
		}
		if i < left {
			n = n.left
		} else {
			i -= left + 1
			n = n.right
		}
	}
	return nil
}
func rankIndex(n *rankNode) int {
	i := rankSize(n.left)
	for n.parent != nil {
		if n.parent.right == n {
			i += 1 + rankSize(n.parent.left)
		}
		n = n.parent
	}
	return i
}

type RankedCache struct {
	mu                   sync.Mutex
	closed               bool
	nextVer              uint64
	root                 *rankNode
	entries              map[string]*rankNode
	capacity, activeSize int
	stop, done           chan struct{}
}

func NewRankedCache(size, activeSize int, interval time.Duration) *RankedCache {
	if size <= 0 {
		size = 1024
	}
	if activeSize < 0 || activeSize > size {
		panic("invalid active cache size")
	}
	c := &RankedCache{capacity: size, activeSize: activeSize, entries: make(map[string]*rankNode), stop: make(chan struct{}), done: make(chan struct{})}
	if interval <= 0 {
		interval = time.Minute
	}
	go c.cleanLoop(interval)
	return c
}
func (c *RankedCache) insertAt(n *rankNode, i int) {
	a, b := rankSplit(c.root, i)
	c.root = rankMerge(rankMerge(a, n), b)
}
func (c *RankedCache) detach(n *rankNode) {
	a, b := rankSplit(c.root, rankIndex(n))
	_, tail := rankSplit(b, 1)
	c.root = rankMerge(a, tail)
}
func (c *RankedCache) remove(n *rankNode) { c.detach(n); delete(c.entries, n.key) }
func (c *RankedCache) enforceCapacity() {
	capacity := max(1, c.capacity-c.activeSize)
	for len(c.entries)-rankEligiblePrefix(c.root, c.activeSize) > capacity {
		for i := len(c.entries) - 1; i >= 0; i-- {
			n := rankAt(c.root, i)
			if i >= c.activeSize || n.hits < 2 {
				c.remove(n)
				break
			}
		}
	}
	for len(c.entries) > c.capacity {
		c.remove(rankAt(c.root, len(c.entries)-1))
	}
}
func (c *RankedCache) promote(n *rankNode, now time.Time) {
	i := rankIndex(n)
	age := now.Sub(n.lastAccess)
	n.lastAccess = now
	if n.hits < ^uint32(0) {
		n.hits++
		if n.hits == 2 {
			for p := n; p != nil; p = p.parent {
				p.eligible++
			}
		}
	}
	if i > 0 {
		pct := 10 + 2*int(min(n.hits, 8))
		if age < time.Minute {
			pct += 10
		} else if age < 10*time.Minute {
			pct += 5
		}
		if n.latency >= 300*time.Millisecond {
			pct += 10
		} else if n.latency >= 100*time.Millisecond {
			pct += 5
		}
		c.detach(n)
		c.insertAt(n, i-max(1, i*pct/100))
	}
	c.enforceCapacity()
}
func (c *RankedCache) live(key string, now time.Time) *rankNode {
	n := c.entries[key]
	if n != nil && !now.Before(n.entry.ExpirationTime) {
		c.remove(n)
		return nil
	}
	return n
}
func (c *RankedCache) IsActive(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.live(key, time.Now())
	return !c.closed && n != nil && n.hits >= 2 && rankIndex(n) < c.activeSize
}
func (c *RankedCache) GetRecord(key string) (Record, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if n := c.live(key, now); !c.closed && n != nil {
		c.promote(n, now)
		return n.entry, true
	}
	return Record{}, false
}
func (c *RankedCache) PeekRecord(key string) (Record, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n := c.live(key, time.Now()); !c.closed && n != nil {
		return n.entry, true
	}
	return Record{}, false
}
func (c *RankedCache) Get(key string) ([]byte, time.Time, time.Time) {
	r, _ := c.GetRecord(key)
	return r.Value, r.StoredTime, r.ExpirationTime
}
func (c *RankedCache) Store(key string, v []byte, t, e time.Time) {
	c.StoreForAccess(key, v, t, e, nil)
}
func (c *RankedCache) StoreWithMetadata(key string, v []byte, t, e time.Time, m any) {
	c.StoreForAccess(key, v, t, e, m)
}
func (c *RankedCache) StoreForAccess(key string, v []byte, t, e time.Time, m any) bool {
	return c.StoreForAccessWithLatency(key, v, t, e, m, 0)
}
func (c *RankedCache) StoreForAccessWithLatency(key string, v []byte, t, e time.Time, m any, latency time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.closed || !now.Before(e) {
		return false
	}
	n := c.live(key, now)
	c.nextVer++
	r := Record{key, append([]byte(nil), v...), t, e, m, c.nextVer}
	if n != nil {
		if n.entry.ExpirationTime.After(e) {
			r.ExpirationTime = n.entry.ExpirationTime
		}
		n.entry = r
		if latency > 0 {
			n.latency = latency
		}
		return true
	}
	count := len(c.entries)
	cold := count - rankEligiblePrefix(c.root, c.activeSize)
	i := min(count, c.capacity*95/100)
	if cold >= max(1, c.capacity-c.activeSize) && i == count && i > 0 {
		i--
	}
	n = &rankNode{key: key, entry: r, priority: rand.Uint64(), size: 1, hits: 1, lastAccess: now, latency: latency}
	c.entries[key] = n
	c.insertAt(n, i)
	c.enforceCapacity()
	return c.entries[key] != nil
}
func (c *RankedCache) TouchExpiration(key string, e time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.live(key, time.Now())
	if c.closed || n == nil {
		return false
	}
	if e.After(n.entry.ExpirationTime) {
		n.entry.ExpirationTime = e
	}
	return true
}
func (c *RankedCache) ReplacePreservingExpiration(key string, version uint64, v []byte, t time.Time, m any) bool {
	return c.ReplacePreservingExpirationWithLatency(key, version, v, t, m, 0)
}
func (c *RankedCache) ReplacePreservingExpirationWithLatency(key string, version uint64, v []byte, t time.Time, m any, latency time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.live(key, time.Now())
	if c.closed || n == nil || n.entry.Version != version {
		return false
	}
	c.nextVer++
	n.entry = Record{key, append([]byte(nil), v...), t, n.entry.ExpirationTime, m, c.nextVer}
	if latency > 0 {
		n.latency = latency
	}
	return true
}
func (c *RankedCache) Snapshot() []Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	var result []Record
	now := time.Now()
	for _, n := range c.entries {
		if !c.closed && now.Before(n.entry.ExpirationTime) {
			result = append(result, n.entry)
		}
	}
	return result
}
func (c *RankedCache) ActiveSnapshot() []Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	var result []Record
	for i := 0; !c.closed && i < min(c.activeSize, len(c.entries)); i++ {
		n := rankAt(c.root, i)
		if n.hits >= 2 && now.Before(n.entry.ExpirationTime) {
			result = append(result, n.entry)
		}
	}
	return result
}
func (c *RankedCache) Len() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.entries) }
func (c *RankedCache) cleanLoop(interval time.Duration) {
	defer close(c.done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stop:
			return
		case now := <-ticker.C:
			c.mu.Lock()
			for _, n := range c.entries {
				if !now.Before(n.entry.ExpirationTime) {
					c.remove(n)
				}
			}
			c.mu.Unlock()
		}
	}
}
func (c *RankedCache) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.stop)
		clear(c.entries)
		c.root = nil
	}
	c.mu.Unlock()
	<-c.done
	return nil
}
