package hot_domain_record

import (
	"bufio"
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pmkol/mosdns-x/pkg/pluginstate"
	"go.uber.org/zap"
)

var claims = struct {
	sync.Mutex
	paths map[string]bool
}{paths: map[string]bool{}}

type persistedStatistics struct {
	Version            int            `json:"version"`
	PluginTag          string         `json:"plugin_tag"`
	ModelFingerprint   string         `json:"model_fingerprint"`
	RootDomain         bool           `json:"root_domain"`
	ExcludeFingerprint string         `json:"exclude_fingerprint"`
	SavedAt            time.Time      `json:"saved_at"`
	HadObservations    bool           `json:"had_observations"`
	Records            []domainRecord `json:"records"`
}

func modelFingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("half-life-30m-2x15m-256bits-diversity-15+15-latency-20-250ms-2q-v1")))
}

// Resolve existing symlinks, including on the parent of an output that has not been created yet.
func canonicalPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) || filepath.Dir(path) == path {
			return "", err
		}
		missing = append(missing, filepath.Base(path))
		path = filepath.Dir(path)
	}
}
func significantMembershipChange(old, next []string) bool {
	size := max(len(old), len(next))
	if size == 0 {
		return false
	}
	members := make(map[string]struct{}, len(old))
	for _, name := range old {
		members[name] = struct{}{}
	}
	common := 0
	for _, name := range next {
		if _, found := members[name]; found {
			common++
		}
	}
	return (size-common)*10 >= size
}

func (p *plugin) releasePaths() {
	claims.Lock()
	defer claims.Unlock()
	delete(claims.paths, p.path)
	delete(claims.paths, p.state)
}
func (p *plugin) startPersistence() error {
	var err error
	p.path, err = canonicalPath(p.path)
	if err != nil {
		return err
	}
	// A missing or inaccessible legacy directory must not prevent startup.
	// Keep its filename reserved to avoid replacing a rollback snapshot.
	legacy, err := pluginstate.LegacyPath("hot_domain_cache", "hot_domain", p.Tag())
	if err != nil {
		p.L().Warn("locate old hot domain snapshot", zap.Error(err))
	} else if p.state, err = canonicalPath(legacy); err != nil {
		p.state = legacy
	}

	var store *pluginstate.Store
	if p.M() != nil {
		store = p.M().PluginState()
	}
	if store != nil {
		for _, reserved := range []string{store.Path(), filepath.Join(filepath.Dir(store.Path()), "settings.yaml")} {
			name, err := canonicalPath(reserved)
			if err != nil {
				return err
			}
			if p.path == name {
				return fmt.Errorf("hot domain output conflicts with runtime storage: %s", p.path)
			}
		}
	}
	claims.Lock()
	if p.path == p.state || claims.paths[p.path] || claims.paths[p.state] {
		claims.Unlock()
		return fmt.Errorf("hot domain file is already in use: %s", p.path)
	}
	claims.paths[p.path] = true
	if p.state != "" {
		claims.paths[p.state] = true
	}
	claims.Unlock()
	if err = p.prepareOutput(); err != nil {
		p.L().Warn("prepare output", zap.Error(err))
	}
	if store != nil {
		p.enablePersistence(store, legacy)
	}
	p.worker.Add(1)
	go p.runPersistence()
	return nil
}
func (p *plugin) prepareOutput() error {
	if err := os.MkdirAll(filepath.Dir(p.path), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(p.path, os.O_CREATE|os.O_RDONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	if len(p.exclude.exact)+len(p.exclude.suffixes) == 0 {
		return nil
	}
	stat, err := f.Stat()
	if err != nil {
		return err
	}
	if stat.Size() > 512<<20 {
		return errors.New("existing hot domain output exceeds 512 MiB")
	}
	r := bufio.NewReader(f)
	var keep bytes.Buffer
	changed := false
	for {
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			content := strings.TrimRight(line, "\r\n")
			name := strings.TrimSuffix(strings.TrimPrefix(content, p.prefix), p.args.Suffix)
			if p.exclude.matches(name) {
				changed = true
			} else {
				keep.WriteString(line)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if changed {
		return writeFileAtomically(p.path, keep.Bytes(), 0644)
	}
	return nil
}

// Remember whether the exporter has owned the TXT file, even after all its
// records have expired. The reserved key cannot be a DNS name.
const observedKey = "\x00"

func (p *plugin) enablePersistence(store *pluginstate.Store, legacy string) {
	// Exclusions are applied per row, allowing the other names to keep their
	// history after a change. Switching the grouping model invalidates all rows.
	table, err := store.Bind(PluginType, p.Tag(), pluginstate.Fingerprint(modelFingerprint(), p.args.RootDomain), func() ([]pluginstate.Row, error) {
		return p.migrate(legacy)
	})
	if err != nil {
		p.L().Warn("hot domain migration or storage unavailable", zap.Error(err))
	}
	if table == nil {
		return
	}
	if err := p.restore(table); err != nil {
		p.L().Warn("hot domain restore incomplete", zap.Error(err))
	}
}

func validRecord(r domainRecord, now time.Time) bool {
	return r.Name != observedKey && validDomainName(r.Name) && !strings.ContainsRune(r.Name, 0) &&
		r.Name == strings.ToLower(r.Name) && !r.UpdatedAt.IsZero() && !r.LastSeen.IsZero() &&
		!r.LastSeen.After(now) && !r.UpdatedAt.After(now) && r.Requests > 0 && !math.IsNaN(r.Count) &&
		r.Count >= 0 && r.LatencyMass >= 0
}

func (p *plugin) migrate(path string) ([]pluginstate.Row, error) {
	var s persistedStatistics
	if err := pluginstate.ReadLegacy(path, &s); err != nil {
		return nil, err
	}
	now := time.Now()
	if s.Version != 2 || s.ModelFingerprint != modelFingerprint() || s.PluginTag != p.Tag() || s.RootDomain != p.args.RootDomain || s.SavedAt.IsZero() || s.SavedAt.After(now) || !s.HadObservations && len(s.Records) > 0 {
		return nil, errors.New("incompatible hot domain snapshot")
	}
	var rows []pluginstate.Row
	if s.HadObservations {
		rows = append(rows, pluginstate.Row{Key: observedKey, Value: []byte{1}})
	}
	seen := map[string]bool{}
	for _, r := range s.Records {
		if seen[r.Name] || !validRecord(r, now) {
			return nil, errors.New("invalid hot domain record")
		}
		seen[r.Name] = true
		if !recordAlive(r, now) || p.exclude.matches(r.Name) {
			continue
		}
		row, err := pluginstate.Encode(r.Name, r)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (p *plugin) restore(table *pluginstate.Table) error {
	p.journal = pluginstate.NewJournal[string, domainRecord](table)
	now := time.Now()
	var invalid int
	var records []*domainRecord
	err := table.Read(func(key string, data []byte) error {
		p.journal.Loaded(key)
		if key == observedKey {
			p.observed = bytes.Equal(data, []byte{1})
			return nil
		}
		var r domainRecord
		if json.Unmarshal(data, &r) != nil || r.Name != key || !validRecord(r, now) {
			invalid++
			p.journal.Removed(key)
			return nil
		}
		if !recordAlive(r, now) || p.exclude.matches(key) {
			p.journal.Removed(key)
			return nil
		}
		advanceRecord(&r, now)
		records = append(records, &r)
		return nil
	})
	slices.SortFunc(records, func(a, b *domainRecord) int { return a.LastSeen.Compare(b.LastSeen) })
	for _, r := range records {
		queue := &p.probation
		if r.Protected {
			queue = &p.protected
		}
		p.entries[r.Name] = queue.PushBack(r)
	}
	p.enforceCapacity()
	if invalid > 0 {
		return errors.Join(err, fmt.Errorf("ignored %d invalid domain records", invalid))
	}
	return err
}
func (p *plugin) save() error {
	return p.journal.Flush(&p.mu, func(k string) domainRecord {
		if k == observedKey {
			return domainRecord{}
		}
		return *p.entries[k].Value.(*domainRecord)
	}, func(k string, r domainRecord, present bool) (pluginstate.Row, error) {
		if !present {
			return pluginstate.Row{Key: k}, nil
		}
		if k == observedKey {
			return pluginstate.Row{Key: observedKey, Value: []byte{1}}, nil
		}
		return pluginstate.Encode(k, r)
	})
}

func (p *plugin) snapshot(now time.Time) ([]domainRecord, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]domainRecord, 0, len(p.entries))
	for _, queue := range []*list.List{&p.probation, &p.protected} {
		for e := queue.Front(); e != nil; {
			next := e.Next()
			r := e.Value.(*domainRecord)
			if recordAlive(*r, now) {
				copy := *r
				advanceRecord(&copy, now)
				out = append(out, copy)
			} else {
				p.remove(e)
			}
			e = next
		}
	}
	return out, p.observed
}
func (p *plugin) runPersistence() {
	defer p.worker.Done()
	poll := time.NewTicker(10 * time.Second)
	defer poll.Stop()
	save := time.NewTicker(10 * time.Minute)
	defer save.Stop()
	interval := time.Duration(p.args.Interval) * time.Second
	var last []string
	var published, pendingSince time.Time
	flush := func(force, persist bool) {
		now := time.Now()
		records, observed := p.snapshot(now)
		if observed && (force || now.Sub(published) >= interval) {
			rank := rankRecords(records, p.args.Size, now)
			_, statErr := os.Stat(p.path)
			if slices.Equal(rank, last) && statErr == nil && !published.IsZero() {
				pendingSince = time.Time{}
			} else {
				if pendingSince.IsZero() {
					pendingSince = now
				}
				due := force || published.IsZero() || os.IsNotExist(statErr) || (now.Sub(published) >= 30*time.Second && (significantMembershipChange(last, rank) || now.Sub(pendingSince) >= 5*time.Minute))
				if due {
					var b strings.Builder
					for _, name := range rank {
						fmt.Fprintln(&b, p.prefix+name+p.args.Suffix)
					}
					if err := writeFileAtomically(p.path, []byte(b.String()), 0644); err != nil {
						p.L().Warn("publish hot domains", zap.Error(err))
					} else {
						last = rank
						published = now
						pendingSince = time.Time{}
					}
				}
			}
		}
		if persist {
			if err := p.save(); err != nil {
				p.L().Warn("save hot domain statistics", zap.Error(err))
			}
		}
	}
	for {
		select {
		case <-p.stop:
			flush(true, true)
			return
		case <-poll.C:
			flush(false, false)
		case <-save.C:
			flush(false, true)
		}
	}
}
func writeFileAtomically(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".hot-domain-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncPersistenceDirectory(dir)
}
