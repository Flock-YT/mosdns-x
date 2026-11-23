package hot_domain_record

import (
	"bufio"
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go.uber.org/zap"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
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
func safeStateFileName(tag string) string {
	var b strings.Builder
	for _, r := range tag {
		if b.Len() >= 64 {
			break
		}
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if base == "" {
		base = "plugin"
	}
	return fmt.Sprintf("hot_domain_%s_%x.json", base, sha256.Sum256([]byte(tag)))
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
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	p.state = filepath.Join(filepath.Dir(exe), "hot_domain_cache", safeStateFileName(p.Tag()))
	p.path, err = canonicalPath(p.path)
	if err != nil {
		return err
	}
	p.state, err = canonicalPath(p.state)
	if err != nil {
		return err
	}
	claims.Lock()
	if p.path == p.state || claims.paths[p.path] || claims.paths[p.state] {
		claims.Unlock()
		return fmt.Errorf("hot domain file is already in use: %s", p.path)
	}
	claims.paths[p.path] = true
	claims.paths[p.state] = true
	claims.Unlock()
	if err = p.prepareOutput(); err != nil {
		p.L().Warn("prepare output", zap.Error(err))
	}
	if err = p.restoreStatistics(); err != nil {
		p.L().Warn("restore; starting with empty statistics", zap.Error(err))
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
func (p *plugin) restoreStatistics() error {
	f, err := os.Open(p.state)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() > 384<<20 {
		return errors.New("statistics snapshot exceeds 384 MiB")
	}
	var s persistedStatistics
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid trailing statistics data")
	}
	if s.Version != 2 || s.ModelFingerprint != modelFingerprint() || s.PluginTag != p.Tag() || s.RootDomain != p.args.RootDomain {
		return errors.New("incompatible statistics model")
	}
	seen := map[string]bool{}
	for _, r := range s.Records {
		if seen[r.Name] || !validDomainName(r.Name) || r.UpdatedAt.IsZero() || r.LastSeen.IsZero() || r.Requests == 0 || math.IsNaN(r.Count) || r.Count < 0 || r.LatencyMass < 0 {
			return errors.New("invalid statistics record")
		}
		seen[r.Name] = true
	}
	now := time.Now()
	for _, record := range s.Records {
		if !recordAlive(record, now) || p.exclude.matches(record.Name) {
			continue
		}
		r := record
		advanceRecord(&r, now)
		queue := &p.probation
		if r.Protected {
			queue = &p.protected
		}
		p.entries[r.Name] = queue.PushBack(&r)
	}
	p.enforceCapacity()
	p.observed = s.HadObservations
	return nil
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
			sort.SliceStable(records, func(i, j int) bool { return records[i].Name < records[j].Name })
			snapshot := persistedStatistics{2, p.Tag(), modelFingerprint(), p.args.RootDomain, p.exclude.fingerprint(), now, observed, records}
			data, err := json.Marshal(&snapshot)
			if err == nil {
				err = writeFileAtomically(p.state, append(data, '\n'), 0600)
			}
			if err != nil {
				p.L().Warn("save statistics", zap.Error(err))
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
