package hot_domain_record

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/pmkol/mosdns-x/coremain"
	"github.com/pmkol/mosdns-x/pkg/dnsutils"
	"github.com/pmkol/mosdns-x/pkg/executable_seq"
	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"github.com/pmkol/mosdns-x/pkg/query_context"
)

const PluginType = "hot_domain_record"

func init() { coremain.RegNewPluginFunc(PluginType, Init, func() any { return new(Args) }) }

type Args struct {
	Size       int      `yaml:"size"`
	Prefix     *string  `yaml:"prefix"`
	Suffix     string   `yaml:"suffix"`
	File       string   `yaml:"file"`
	Interval   int      `yaml:"interval"`
	Exclude    []string `yaml:"exclude"`
	RootDomain bool     `yaml:"root_domain"`
}
type plugin struct {
	*coremain.BP
	args                 Args
	prefix               string
	exclude              *domainExclusions
	mark                 uint
	capacity             int
	mu                   sync.Mutex
	entries              map[string]*list.Element
	probation, protected list.List
	closed, observed     bool
	active, worker       sync.WaitGroup
	stop                 chan struct{}
	once                 sync.Once
	path, state          string
	journal              *pluginstate.Journal[string, domainRecord]
}

func Init(bp *coremain.BP, v any) (coremain.Plugin, error) {
	a := *v.(*Args)
	if a.Size == 0 {
		a.Size = 100
	}
	if a.Size < 1 || a.Size > 100000 {
		return nil, fmt.Errorf("size must be between 1 and %d", 100000)
	}
	if a.Interval < 0 || int64(a.Interval) > math.MaxInt64/int64(time.Second) {
		return nil, fmt.Errorf("interval must be a non-negative number of seconds within time.Duration range")
	}
	prefix := "domain:"
	if a.Prefix != nil {
		prefix = *a.Prefix
	}
	if strings.ContainsAny(prefix+a.Suffix, "\n\r\x00") {
		return nil, fmt.Errorf("prefix and suffix must not contain newlines or NUL bytes")
	}
	if len(prefix)+len(a.Suffix) > 4096 {
		return nil, fmt.Errorf("prefix and suffix exceed the combined 4096-byte limit")
	}
	if a.File == "" {
		a.File = "./DomainList/HotDomain/HotDomain.txt"
	}
	if strings.TrimSpace(a.File) == "" || strings.IndexByte(a.File, 0) >= 0 {
		return nil, fmt.Errorf("file must be a non-empty path without NUL bytes")
	}
	exclude, err := compileDomainExclusions(a.Exclude)
	if err != nil {
		return nil, err
	}
	mark, err := query_context.AllocateMark()
	if err != nil {
		return nil, err
	}
	path, err := filepath.Abs(a.File)
	if err != nil {
		return nil, err
	}
	p := &plugin{BP: bp, args: a, prefix: prefix, exclude: exclude, mark: mark, path: path, entries: map[string]*list.Element{}, capacity: min(262144, max(2048, 16*a.Size)), stop: make(chan struct{})}
	if err := p.startPersistence(); err != nil {
		return nil, err
	}
	return p, nil
}
func sourceHash(kind, value string) byte {
	sum := sha256.Sum256([]byte(kind + ":" + value))
	return sum[0]
}
func sourceBits(bitmap *[2][4]uint64, hash byte) { bitmap[0][hash>>6] |= 1 << (hash & 63) }
func (p *plugin) Exec(ctx context.Context, q *query_context.Context, next executable_seq.ExecutableChainNode) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	p.active.Add(1)
	p.mu.Unlock()
	defer p.active.Done()
	msg := q.Q()
	if q.IsReplay() || q.HasMark(p.mark) || msg.Response || msg.Opcode != dns.OpcodeQuery || len(msg.Question) != 1 || msg.Question[0].Qclass != dns.ClassINET {
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	name := strings.TrimSuffix(dns.CanonicalName(msg.Question[0].Name), ".")
	if !validDomainName(name) || p.exclude.matches(name) {
		return executable_seq.ExecChainNode(ctx, q, next)
	}
	if p.args.RootDomain {
		var ok bool
		name, ok = rootDomainName(name)
		if !ok || p.exclude.matches(name) {
			return executable_seq.ExecChainNode(ctx, q, next)
		}
	}
	q.AddMark(p.mark)
	client := q.ReqMeta().GetClientAddr().Unmap().WithZone("")
	var ecs netip.Prefix
	if e := dnsutils.GetMsgECS(msg); e != nil {
		if ip, ok := netip.AddrFromSlice(e.Address); ok {
			ecs = netip.PrefixFrom(ip.Unmap(), int(e.SourceNetmask)).Masked()
		}
	}
	start := time.Now()
	err := executable_seq.ExecChainNode(ctx, q, next)
	if r := q.R(); err == nil && ctx.Err() == nil && r != nil && r.Response && r.Rcode == dns.RcodeSuccess && !r.Truncated {
		p.observe(name, client, ecs, time.Since(start), time.Now())
	}
	return err
}
func (p *plugin) observe(name string, client netip.Addr, ecs netip.Prefix, latency time.Duration, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.observed {
		p.observed = true
		p.journal.Changed(observedKey)
	}
	e := p.entries[name]
	var r *domainRecord
	if e != nil {
		r = e.Value.(*domainRecord)
		if !recordAlive(*r, now) {
			p.remove(e)
			e = nil
		}
	}
	if e == nil {
		r = &domainRecord{Name: name, UpdatedAt: now, BitmapEpoch: now.Unix() / 900}
		e = p.probation.PushBack(r)
		p.entries[name] = e
	}
	advanceRecord(r, now)
	r.LastSeen = now
	if r.Requests < math.MaxUint64 {
		r.Requests++
	}
	r.Count++
	r.LatencyMass += min(1, max(0, float64(latency)/float64(250*time.Millisecond)))
	if client.IsValid() {
		sourceBits(&r.Clients, sourceHash("ip", client.String()))
	}
	if ecs.IsValid() {
		sourceBits(&r.ECS, sourceHash("ecs", ecs.String()))
	}
	if r.Protected {
		p.protected.MoveToBack(e)
	} else if r.Requests >= 2 {
		p.probation.Remove(e)
		r.Protected = true
		p.entries[name] = p.protected.PushBack(r)
	} else {
		p.probation.MoveToBack(e)
	}
	p.journal.Changed(name)
	p.enforceCapacity()
}
func (p *plugin) remove(e *list.Element) {
	r := e.Value.(*domainRecord)
	delete(p.entries, r.Name)
	p.journal.Removed(r.Name)
	if r.Protected {
		p.protected.Remove(e)
	} else {
		p.probation.Remove(e)
	}
}
func (p *plugin) enforceCapacity() {
	for p.protected.Len() > p.capacity-p.capacity/4 {
		e := p.protected.Front()
		r := e.Value.(*domainRecord)
		p.protected.Remove(e)
		r.Protected = false
		p.journal.Changed(r.Name)
		p.entries[r.Name] = p.probation.PushBack(r)
	}
	for p.probation.Len() > p.capacity/4 {
		p.remove(p.probation.Front())
	}
}
func (p *plugin) Close() error {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.active.Wait()
		close(p.stop)
		p.worker.Wait()
		p.releasePaths()
	})
	return nil
}
