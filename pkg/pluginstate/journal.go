package pluginstate

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// LegacyPath is only used for the first, read-only import.
func LegacyPath(directory, prefix, tag string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(exe), directory, LegacyName(prefix, tag)), nil
}

// Journal coalesces changes under the plugin's existing mutex. Evicting a
// never-persisted key leaves no tombstone, even under sustained cache churn.
// Methods except Flush must be called under that mutex or before startup.
type Journal[K comparable, V any] struct {
	table *Table
	saved map[K]bool
	dirty map[K]bool
}

func NewJournal[K comparable, V any](table *Table) *Journal[K, V] {
	return &Journal[K, V]{table: table, saved: make(map[K]bool), dirty: make(map[K]bool)}
}

func (j *Journal[K, V]) Loaded(key K) { j.saved[key] = true }

func (j *Journal[K, V]) Changed(key K) {
	if j != nil {
		j.dirty[key] = true
	}
}

func (j *Journal[K, V]) Removed(key K) {
	if j == nil {
		return
	}
	if j.saved[key] {
		j.dirty[key] = false
	} else {
		delete(j.dirty, key)
	}
}

// Flush uses a single background writer. Read immutable values (or copies)
// while locked, then encode and write outside the DNS path. Concurrent edits
// stay in the next batch, and failed batches are retried from current RAM.
func (j *Journal[K, V]) Flush(mu sync.Locker, peek func(K) V, encode func(K, V, bool) (Row, error)) error {
	if j == nil {
		return nil
	}
	// Snapshot only the keys. Large sets of changed domains would otherwise
	// pin the entire cache plus its encoding and Bolt pages at the same time.
	mu.Lock()
	keys := slices.AppendSeq(make([]K, 0, len(j.dirty)), maps.Keys(j.dirty))
	mu.Unlock()
	for chunk := range slices.Chunk(keys, 2048) {
		if err := j.flushChunk(mu, chunk, peek, encode); err != nil {
			return err
		}
	}
	return nil
}

func (j *Journal[K, V]) flushChunk(mu sync.Locker, keys []K, peek func(K) V, encode func(K, V, bool) (Row, error)) error {
	type change struct {
		key            K
		value          V
		present, saved bool
	}
	batch := make([]change, 0, len(keys))
	mu.Lock()
	for _, key := range keys {
		present, ok := j.dirty[key]
		if !ok {
			continue
		}
		c := change{key: key, present: present, saved: j.saved[key]}
		if present {
			c.value = peek(key)
			// A concurrent eviction now needs a tombstone.
			j.saved[key] = true
		}
		batch = append(batch, c)
		delete(j.dirty, key)
	}
	mu.Unlock()

	rows := make([]Row, 0, len(batch))
	var err error
	for _, c := range batch {
		var row Row
		row, err = encode(c.key, c.value, c.present)
		if err != nil {
			break
		}
		rows = append(rows, row)
	}
	if err == nil {
		err = j.table.write(rows)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, c := range batch {
		if err == nil {
			if !c.present {
				delete(j.saved, c.key)
				if !j.dirty[c.key] {
					delete(j.dirty, c.key)
				}
			}
			continue
		}
		if !c.saved {
			delete(j.saved, c.key)
		}
		if _, changed := j.dirty[c.key]; !changed {
			j.dirty[c.key] = c.present
		}
		if !j.saved[c.key] && !j.dirty[c.key] {
			delete(j.dirty, c.key)
		}
	}
	return err
}

// Periodic batches changes independently of request traffic. The caller
// stops the worker and waits for it before flushing once more on shutdown.
func Periodic(ctx context.Context, wg *sync.WaitGroup, save func()) {
	wg.Go(func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				save()
			}
		}
	})
}
