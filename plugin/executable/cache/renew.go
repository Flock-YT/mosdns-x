package cache

import (
	"context"
	"fmt"
	"github.com/pmkol/mosdns-x/pkg/cache/mem_cache"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/query_context"
	"go.uber.org/zap"
	"math"
	"sort"
	"time"
)

type refreshReplay struct {
	query   *query_context.Context
	next    executable_seq.ExecutableChainNode
	staleAt time.Time
}
type recordCache interface {
	GetRecord(string) (mem_cache.Record, bool)
	PeekRecord(string) (mem_cache.Record, bool)
	Snapshot() []mem_cache.Record
}

func validateRenewArgs(a *Args) error {
	const limit = math.MaxInt64 / int64(time.Second)
	if a.RenewInterval < 0 || int64(a.RenewInterval) > limit {
		return fmt.Errorf("renew_interval must be non-negative and fit in a time.Duration (seconds)")
	}
	if a.QueryCache {
		if a.Redis != "" {
			return fmt.Errorf("query_cache is supported only by the memory cache, not redis")
		}
		if a.LazyCacheTTL <= 0 || int64(a.LazyCacheTTL) > limit {
			return fmt.Errorf("query_cache requires positive lazy_cache_ttl that fits in a time.Duration")
		}
		if a.Size < 0 || a.ActiveSize < 0 {
			return fmt.Errorf("query_cache size and active_size must be non-negative")
		}
		size := a.Size
		if size == 0 {
			size = 1024
		}
		if a.ActiveSize == 0 || a.ActiveSize > size {
			a.ActiveSize = (size/100)*15 + (size%100)*15/100
		}
	} else if a.RenewInterval <= 0 || a.LazyCacheTTL <= 0 {
		return nil
	} else if a.Redis != "" {
		return fmt.Errorf("renew_interval with lazy_cache_ttl is supported only by the memory cache, not redis")
	}
	if a.MaxConcurrence < 0 {
		return fmt.Errorf("max_concurrence must be positive or zero (default %d)", 15)
	}
	if a.MaxConcurrence == 0 {
		a.MaxConcurrence = 15
	}
	return nil
}
func (c *cachePlugin) metadataEnabled() bool {
	return c.args.QueryCache || (c.args.RenewInterval > 0 && c.args.LazyCacheTTL > 0)
}
func (c *cachePlugin) readRecord(key string, access bool) (mem_cache.Record, bool) {
	if m, ok := c.backend.(recordCache); ok {
		if access {
			return m.GetRecord(key)
		}
		return m.PeekRecord(key)
	}
	value, stored, expiration := c.backend.Get(key)
	return mem_cache.Record{Key: key, Value: value, StoredTime: stored, ExpirationTime: expiration}, value != nil && time.Now().Before(expiration)
}
func (c *cachePlugin) startBackground() {
	c.refreshCtx, c.refreshCancel = context.WithCancel(context.Background())
	c.inFlight = make(map[string]struct{})
	if !c.metadataEnabled() {
		return
	}
	c.refreshWG.Add(1)
	go c.renewLoop()
}
func (c *cachePlugin) renewLoop() {
	defer c.refreshWG.Done()
	var periodic, active <-chan time.Time
	if c.args.RenewInterval > 0 {
		tick := time.NewTicker(time.Duration(c.args.RenewInterval) * time.Second)
		defer tick.Stop()
		periodic = tick.C
	}
	if c.args.QueryCache {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		active = tick.C
	}
	for {
		var records []mem_cache.Record
		var cutoff time.Time
		select {
		case <-c.refreshCtx.Done():
			return
		case now := <-periodic:
			records = c.backend.(recordCache).Snapshot()
			cutoff = now
		case now := <-active:
			records = c.backend.(*mem_cache.RankedCache).ActiveSnapshot()
			cutoff = now.Add(5 * time.Second)
		}
		pending := records[:0]
		for _, r := range records {
			meta, _ := r.Metadata.(*refreshReplay)
			if meta != nil && !meta.staleAt.After(cutoff) {
				pending = append(pending, r)
			}
		}
		sort.Slice(pending, func(i, j int) bool {
			a, b := pending[i], pending[j]
			ta, tb := a.Metadata.(*refreshReplay).staleAt, b.Metadata.(*refreshReplay).staleAt
			if ta.Equal(tb) {
				return a.Key < b.Key
			}
			return ta.Before(tb)
		})
		for _, r := range pending {
			c.startRefresh(r, r.Metadata.(*refreshReplay), true)
		}
	}
}
func (c *cachePlugin) startRefresh(record mem_cache.Record, replay *refreshReplay, periodic bool) {
	c.refreshMu.Lock()
	if _, ok := c.inFlight[record.Key]; ok || c.refreshClosed || (periodic && c.periodicActive >= c.args.MaxConcurrence) {
		c.refreshMu.Unlock()
		return
	}
	c.inFlight[record.Key] = struct{}{}
	if periodic {
		c.periodicActive++
	}
	c.refreshWG.Add(1)
	c.refreshMu.Unlock()
	go func() {
		defer c.refreshWG.Done()
		defer func() {
			c.refreshMu.Lock()
			delete(c.inFlight, record.Key)
			if periodic {
				c.periodicActive--
			}
			c.refreshMu.Unlock()
		}()
		q := replay.query.CopyForReplay()
		ctx, cancel := context.WithTimeout(c.refreshCtx, q.QueryTimeout())
		defer cancel()
		started := time.Now()
		err := executable_seq.ExecChainNode(ctx, q, replay.next)
		if err != nil {
			c.L().Warn("failed to refresh cache; old entry lifetime unchanged", zap.Error(err))
			return
		}
		if q.R() == nil {
			return
		}
		if err = c.storeResponse(record.Key, q.R(), replay, &record, time.Since(started)); err != nil {
			c.L().Warn("failed to store cache refresh; old entry lifetime unchanged", zap.Error(err))
		}
	}()
}
