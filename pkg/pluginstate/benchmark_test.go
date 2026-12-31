package pluginstate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Compare the same 1% changes with a full legacy snapshot. The byte metric
// counts logical payload, not filesystem write amplification or fsync cost.
func BenchmarkPluginState(b *testing.B) {
	const size = 10_000
	type item struct {
		Name  string
		Tag   string
		Value int
	}
	items := make([]item, size)
	for i := range items {
		items[i] = item{fmt.Sprintf("%08d.example", i), strings.Repeat("v", 128), i}
	}
	dir := b.TempDir()
	path := filepath.Join(dir, "legacy.json")
	store, err := Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	table, err := store.Bind("kind", "tag", "version", nil)
	if err != nil {
		b.Fatal(err)
	}
	j := NewJournal[int, item](table)
	var mu sync.Mutex
	var written int64
	flush := func() error {
		return j.Flush(&mu, func(key int) item { return items[key] }, func(k int, v item, _ bool) (Row, error) {
			r, err := Encode(v.Name, v)
			written += int64(len(r.Key) + len(r.Value))
			return r, err
		})
	}
	for i := range items {
		j.Changed(i)
	}
	if err := flush(); err != nil {
		b.Fatal(err)
	}
	save := func() error {
		data, err := json.Marshal(items)
		if err != nil {
			return err
		}
		written += int64(len(data))
		f, err := os.Create(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err = f.Write(data); err != nil {
			return err
		}
		return f.Sync()
	}
	if err := save(); err != nil {
		b.Fatal(err)
	}
	for _, method := range []string{"snapshot", "incremental"} {
		b.Run(method+"-write", func(b *testing.B) {
			written = 0
			for b.Loop() {
				for i := 0; i < size; i += 100 {
					items[i].Value++
					if method == "incremental" {
						j.Changed(i)
					}
				}
				write := flush
				if method == "snapshot" {
					write = save
				}
				if err := write(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(written)/float64(b.N), "payload-B/op")
		})
	}
	if err := store.Close(); err != nil {
		b.Fatal(err)
	}
	b.Run("snapshot-load", func(b *testing.B) {
		for b.Loop() {
			var out []item
			if err := ReadLegacy(path, &out); err != nil || len(out) != size {
				b.Fatal(err, len(out))
			}
		}
	})
	b.Run("incremental-load", func(b *testing.B) {
		for b.Loop() {
			store, err := Open(dir)
			if err != nil {
				b.Fatal(err)
			}
			table, err := store.Bind("kind", "tag", "version", nil)
			if err != nil {
				b.Fatal(err)
			}
			count := 0
			err = table.Read(func(k string, data []byte) error {
				var rec item
				count++
				return json.Unmarshal(data, &rec)
			})
			if err != nil || count != size {
				b.Fatal(err, count)
			}
			if err := store.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
}
