package ecs_cache

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/lru"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/pmkol/mosdns-x/pkg/query_context"
)

const PluginType = "ecs_cache"

func init() { coremain.RegNewPluginFunc(PluginType, Init, func() any { return new(Args) }) }

type Args struct {
	Size         int `yaml:"size"`
	CacheTimeout int `yaml:"cache_timeout"`
}

func (a *Args) Init() error {
	if a.Size < 0 {
		return fmt.Errorf("invalid size %d, should be greater than zero", a.Size)
	}
	if a.CacheTimeout < 0 {
		return fmt.Errorf("invalid cache_timeout %d, should be greater than zero", a.CacheTimeout)
	}
	if a.Size == 0 {
		a.Size = 1024
	}
	if a.CacheTimeout == 0 {
		a.CacheTimeout = 1440
	}
	if int64(a.CacheTimeout) > math.MaxInt64/int64(time.Minute) {
		return fmt.Errorf("cache_timeout %d is too large", a.CacheTimeout)
	}
	return nil
}

type cacheSlot struct {
	ecs                  *dns.EDNS0_SUBNET
	refreshAt, expiresAt time.Time
}
type cacheEntry struct{ a, aaaa *cacheSlot }
type ecsCachePlugin struct {
	*coremain.BP
	mu        sync.Mutex
	cache     *lru.LRU[string, cacheEntry]
	timeout   time.Duration
	now       func() time.Time
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
	closed    bool
	journal   *pluginstate.Journal[slotID, *cacheSlot]
}

func Init(bp *coremain.BP, v any) (coremain.Plugin, error) {
	args := v.(*Args)
	if err := args.Init(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &ecsCachePlugin{BP: bp, timeout: time.Duration(args.CacheTimeout) * time.Minute, now: time.Now, cancel: cancel}
	p.cache = lru.NewLRU[string, cacheEntry](args.Size, p.evicted)
	if bp.M() != nil && bp.M().PluginState() != nil {
		p.enablePersistence(ctx, bp.M().PluginState(), args.Size)
	}
	return p, nil
}
func (p *ecsCachePlugin) Close() error {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.cancel()
		p.wg.Wait()
		p.save()
	})
	return nil
}
func (p *ecsCachePlugin) Exec(context.Context, *query_context.Context, executable_seq.ExecutableChainNode) error {
	return errors.New("ecs_cache requires exactly one key argument")
}

type keyedExecutable struct {
	plugin *ecsCachePlugin
	key    string
}

func (p *ecsCachePlugin) BindExecutableArgs(args []string) (executable_seq.Executable, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("want exactly one key, got %d arguments", len(args))
	}
	key := strings.TrimSpace(args[0])
	if key == "" {
		return nil, errors.New("key cannot be empty")
	}
	return &keyedExecutable{p, key}, nil
}
func (e *keyedExecutable) Exec(ctx context.Context, q *query_context.Context, next executable_seq.ExecutableChainNode) error {
	return e.plugin.exec(e.key, ctx, q, next)
}
func cloneValidECS(e *dns.EDNS0_SUBNET) *dns.EDNS0_SUBNET {
	if e == nil || e.SourceScope != 0 {
		return nil
	}
	addr := e.Address
	switch e.Family {
	case 0:
		if e.SourceNetmask != 0 {
			return nil
		}
		addr = nil
	case 1:
		if e.SourceNetmask > 32 || addr.To4() == nil {
			return nil
		}
		// Keep the original wire decoder representation in persisted records.
	case 2:
		if e.SourceNetmask > 128 || len(addr) != net.IPv6len || addr.To4() != nil {
			return nil
		}
	default:
		return nil
	}
	clone := *e
	clone.Code = dns.EDNS0SUBNET
	clone.Address = slices.Clone(addr)
	return &clone
}

func (p *ecsCachePlugin) lookup(key string, aaaa bool, ecs *dns.EDNS0_SUBNET) *dns.EDNS0_SUBNET {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	now := p.now()
	entry, _ := p.cache.Get(key)
	slot := &entry.a
	if aaaa {
		slot = &entry.aaaa
	}
	if *slot != nil && !now.Before((*slot).expiresAt) {
		*slot = nil
		p.journal.Removed(slotID{key, aaaa})
		if entry.a == nil && entry.aaaa == nil {
			p.cache.Del(key)
		} else {
			p.cache.Add(key, entry)
		}
	}
	if ecs != nil && (*slot == nil || !now.Before((*slot).refreshAt)) {
		*slot = &cacheSlot{ecs: ecs, refreshAt: now.Add(p.timeout - p.timeout/20), expiresAt: now.Add(p.timeout)}
		p.cache.Add(key, entry)
		p.journal.Changed(slotID{key, aaaa})
	}
	if *slot == nil {
		return nil
	}
	return cloneValidECS((*slot).ecs)
}
func (p *ecsCachePlugin) exec(key string, ctx context.Context, q *query_context.Context, next executable_seq.ExecutableChainNode) error {
	msg := q.Q()
	if len(msg.Question) != 1 || msg.Question[0].Qclass != dns.ClassINET {
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	qt := msg.Question[0].Qtype
	if qt != dns.TypeA && qt != dns.TypeAAAA {
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	origOPT := msg.IsEdns0()
	incoming := cloneValidECS(dnsutils.GetMsgECS(msg))
	ecs := p.lookup(key, qt == dns.TypeAAAA, incoming)
	if ecs == nil {
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	opt := origOPT
	if opt == nil {
		opt = dnsutils.UpgradeEDNS0(msg)
	}
	dnsutils.AddECS(opt, ecs, true)
	if err := executable_seq.ExecChainNode(ctx, q, next); err != nil {
		return err
	}
	if r := q.R(); r != nil && incoming == nil {
		if origOPT == nil {
			dnsutils.RemoveEDNS0(r)
		} else {
			dnsutils.RemoveMsgECS(r)
		}
	}
	return nil
}
