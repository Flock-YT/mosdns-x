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

package cache

import (
	"context"
	"fmt"
	"time"

	"github.com/go-redis/redis/v8"
	"github.com/golang/snappy"
	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"go.uber.org/zap"
	"sync"

	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/cache"
	"github.com/pmkol/mosdns-x/pkg/cache/mem_cache"
	"github.com/pmkol/mosdns-x/pkg/cache/redis_cache"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/pool"
	"github.com/pmkol/mosdns-x/pkg/query_context"
)

const (
	PluginType = "cache"
)

func init() {
	coremain.RegNewPluginFunc(PluginType, Init, func() interface{} { return new(Args) })

	coremain.RegNewPersetPluginFunc("_default_cache", func(bp *coremain.BP) (coremain.Plugin, error) {
		return newCachePlugin(bp, &Args{})
	})
}

const (
	defaultLazyUpdateTimeout = time.Second * 5
	defaultEmptyAnswerTTL    = time.Second * 300
)

var _ coremain.ExecutablePlugin = (*cachePlugin)(nil)

type Args struct {
	Size              int    `yaml:"size"`
	Redis             string `yaml:"redis"`
	RedisTimeout      int    `yaml:"redis_timeout"`
	LazyCacheTTL      int    `yaml:"lazy_cache_ttl"`
	LazyCacheReplyTTL int    `yaml:"lazy_cache_reply_ttl"`
	QueryCache        bool   `yaml:"query_cache"`
	ActiveSize        int    `yaml:"active_size"`
	RenewInterval     int    `yaml:"renew_interval"`
	MaxConcurrence    int    `yaml:"max_concurrence"`
	CacheEverything   bool   `yaml:"cache_everything"`
	CompressResp      bool   `yaml:"compress_resp"`
	WhenHit           string `yaml:"when_hit"`
}

type cachePlugin struct {
	*coremain.BP
	args *Args

	whenHit        executable_seq.Executable
	backend        cache.Backend
	refreshCtx     context.Context
	refreshCancel  context.CancelFunc
	refreshMu      sync.Mutex
	refreshWG      sync.WaitGroup
	inFlight       map[string]struct{}
	periodicActive int
	refreshClosed  bool
	closeOnce      sync.Once
	closeErr       error

	queryTotal   prometheus.Counter
	hitTotal     prometheus.Counter
	lazyHitTotal prometheus.Counter
	size         prometheus.GaugeFunc
}

func Init(bp *coremain.BP, args interface{}) (p coremain.Plugin, err error) {
	return newCachePlugin(bp, args.(*Args))
}

func newCachePlugin(bp *coremain.BP, args *Args) (*cachePlugin, error) {
	if err := validateRenewArgs(args); err != nil {
		return nil, err
	}
	var c cache.Backend
	if len(args.Redis) != 0 {
		opt, err := redis.ParseURL(args.Redis)
		if err != nil {
			return nil, fmt.Errorf("invalid redis url, %w", err)
		}
		opt.MaxRetries = -1
		r := redis.NewClient(opt)
		rcOpts := redis_cache.RedisCacheOpts{
			Client:        r,
			ClientCloser:  r,
			ClientTimeout: time.Duration(args.RedisTimeout) * time.Millisecond,
			Logger:        bp.L(),
		}
		rc, err := redis_cache.NewRedisCache(rcOpts)
		if err != nil {
			return nil, fmt.Errorf("failed to init redis cache, %w", err)
		}
		c = rc
	} else if args.QueryCache {
		c = mem_cache.NewRankedCache(args.Size, args.ActiveSize, 0)
	} else {
		c = mem_cache.NewMemCache(args.Size, 0)
	}

	if args.LazyCacheReplyTTL <= 0 {
		args.LazyCacheReplyTTL = 5
	}

	var whenHit executable_seq.Executable
	if tag := args.WhenHit; len(tag) > 0 {
		m := bp.M().GetExecutables()
		whenHit = m[tag]
		if whenHit == nil {
			_ = c.Close()
			return nil, fmt.Errorf("cannot find executable %s", tag)
		}
	}

	p := &cachePlugin{
		BP:      bp,
		args:    args,
		whenHit: whenHit,
		backend: c,

		queryTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "query_total",
			Help: "The total number of processed queries",
		}),
		hitTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "hit_total",
			Help: "The total number of queries that hit the cache",
		}),
		lazyHitTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "lazy_hit_total",
			Help: "The total number of queries that hit the expired cache",
		}),
		size: prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "cache_size",
			Help: "Current cache size in records",
		}, func() float64 {
			return float64(c.Len())
		}),
	}
	bp.GetMetricsReg().MustRegister(p.queryTotal, p.hitTotal, p.lazyHitTotal, p.size)
	p.startBackground()
	return p, nil
}

// CacheCounters exposes existing per-instance metrics to the local console.
// Lazy hits are already included in hits.
func (c *cachePlugin) CacheCounters() (queries, hits, lazyHits uint64) {
	value := func(counter prometheus.Counter) uint64 {
		var metric dto.Metric
		_ = counter.Write(&metric)
		return uint64(metric.GetCounter().GetValue())
	}
	return value(c.queryTotal), value(c.hitTotal), value(c.lazyHitTotal)
}

func (c *cachePlugin) Exec(ctx context.Context, qCtx *query_context.Context, next executable_seq.ExecutableChainNode) error {
	started := time.Now()
	c.queryTotal.Inc()
	q := qCtx.Q()
	key, err := c.getMsgKey(q)
	if err != nil {
		c.L().Error("get msg key", qCtx.InfoField(), zap.Error(err))
	}
	if key == "" {
		return executable_seq.ExecChainNode(ctx, qCtx, next)
	}
	access := !qCtx.IsReplay()
	record, ok := c.readRecord(key, access)
	if ok {
		r, err := c.unpackCachedResponse(record.Value)
		if err != nil {
			c.L().Error("lookup cache", qCtx.InfoField(), zap.Error(err))
		} else {
			now := time.Now()
			if access && c.args.LazyCacheTTL > 0 {
				if t, ok := c.backend.(interface{ TouchExpiration(string, time.Time) bool }); ok {
					t.TouchExpiration(key, now.Add(time.Duration(c.args.LazyCacheTTL)*time.Second))
				}
			}
			lazy := !now.Before(record.StoredTime.Add(responseTTL(r)))
			if !lazy || c.args.LazyCacheTTL > 0 {
				if lazy {
					dnsutils.SetTTL(r, uint32(c.args.LazyCacheReplyTTL))
					c.lazyHitTotal.Inc()
					if access {
						c.startRefresh(record, &refreshReplay{query: qCtx.CopyForReplay(), next: next}, false)
					}
				} else {
					dnsutils.SubtractTTL(r, uint32(max(0.0, now.Sub(record.StoredTime).Seconds())))
				}
				c.hitTotal.Inc()
				r.Id = q.Id
				qCtx.SetResponse(r)
				if qCtx.Trace != nil {
					qCtx.Trace.CacheHit = true
				}
				if c.whenHit != nil {
					return c.whenHit.Exec(ctx, qCtx, nil)
				}
				return nil
			}
		}
	}
	var replay *refreshReplay
	if access && c.metadataEnabled() {
		replay = &refreshReplay{query: qCtx.CopyForReplay(), next: next}
	}
	err = executable_seq.ExecChainNode(ctx, qCtx, next)
	if r := qCtx.R(); err == nil && r != nil && (access || c.args.LazyCacheTTL <= 0) {
		if storeErr := c.storeResponse(key, r, replay, nil, time.Since(started)); storeErr != nil {
			c.L().Error("cache store", qCtx.InfoField(), zap.Error(storeErr))
		}
	}
	return err
}

// getMsgKey returns a string key for the query msg, or an empty
// string if query should not be cached.
func (c *cachePlugin) getMsgKey(q *dns.Msg) (string, error) {
	isSimpleQuery := len(q.Question) == 1 && len(q.Answer) == 0 && len(q.Ns) == 0 && len(q.Extra) == 0
	if isSimpleQuery || c.args.CacheEverything {
		msgKey, err := dnsutils.GetMsgKey(q, 0)
		if err != nil {
			return "", fmt.Errorf("failed to unpack query msg, %w", err)
		}
		return msgKey, nil
	}
	return "", nil
}

func (c *cachePlugin) unpackCachedResponse(v []byte) (*dns.Msg, error) {
	if c.args.CompressResp {
		decodeLen, err := snappy.DecodedLen(v)
		if err != nil {
			return nil, fmt.Errorf("snappy decode err: %w", err)
		}
		if decodeLen > dns.MaxMsgSize {
			return nil, fmt.Errorf("invalid snappy data, not a dns msg, data len: %d", decodeLen)
		}
		decompressBuf := pool.GetBuf(decodeLen)
		defer decompressBuf.Release()
		v, err = snappy.Decode(decompressBuf.Bytes(), v)
		if err != nil {
			return nil, fmt.Errorf("snappy decode err: %w", err)
		}
	}
	r := new(dns.Msg)
	if err := r.Unpack(v); err != nil {
		return nil, fmt.Errorf("failed to unpack cached data, %w", err)
	}

	return r, nil
}
func responseTTL(r *dns.Msg) time.Duration {
	if len(r.Answer) == 0 {
		return defaultEmptyAnswerTTL
	}
	return time.Duration(dnsutils.GetMinimalTTL(r)) * time.Second
}
func (c *cachePlugin) storeResponse(key string, r *dns.Msg, replay *refreshReplay, expected *mem_cache.Record, latency time.Duration) error {
	if r.Rcode != dns.RcodeSuccess || r.Truncated {
		return nil
	}
	v, err := dnsutils.PackMsg(r, nil)
	if err != nil {
		return fmt.Errorf("failed to pack response msg, %w", err)
	}
	now := time.Now()
	var expiration time.Time
	if c.args.LazyCacheTTL > 0 {
		expiration = now.Add(time.Duration(c.args.LazyCacheTTL) * time.Second)
	} else {
		ttl := dnsutils.GetMinimalTTL(r)
		if ttl == 0 {
			return nil
		}
		expiration = now.Add(time.Duration(ttl) * time.Second)
	}
	if c.args.CompressResp {
		buf := pool.GetBuf(snappy.MaxEncodedLen(len(v)))
		defer buf.Release()
		v = snappy.Encode(buf.Bytes(), v)
	}
	var meta any
	if replay != nil {
		snapshot := *replay
		snapshot.staleAt = now.Add(responseTTL(r))
		meta = &snapshot
	}
	switch backend := c.backend.(type) {
	case *mem_cache.RankedCache:
		if expected != nil {
			backend.ReplacePreservingExpirationWithLatency(key, expected.Version, v, now, meta, latency)
		} else {
			backend.StoreForAccessWithLatency(key, v, now, expiration, meta, latency)
		}
	case *mem_cache.MemCache:
		if expected != nil {
			backend.ReplacePreservingExpiration(key, expected.Version, v, now, meta)
		} else {
			backend.StoreForAccess(key, v, now, expiration, meta)
		}
	case *redis_cache.RedisCache:
		if expected != nil {
			backend.ReplacePreservingExpiration(key, expected.Value, expected.StoredTime, v, now)
		} else {
			backend.StoreForAccess(key, v, now, expiration)
		}
	}
	return nil
}
func (c *cachePlugin) Close() error {
	c.closeOnce.Do(func() {
		c.refreshMu.Lock()
		c.refreshClosed = true
		c.refreshCancel()
		c.refreshMu.Unlock()
		c.refreshWG.Wait()
		c.closeErr = c.backend.Close()
	})
	return c.closeErr
}
func (c *cachePlugin) Shutdown() error { return c.Close() }
