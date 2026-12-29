package dnsstats

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"hash/maphash"
	"io"
	"os"
	"slices"
)

// Keep exact counts for both rankings. A top-100 per segment is insufficient:
// a name outside every segment's top 100 can still be first over the interval.
// Both the key arena and row count are bounded, even for random subdomains.
const (
	maxDomains = 8192
	nameBudget = 256 << 10
	mergeWidth = 16
	topLimit   = 100
)

type domainCount struct {
	offset            uint32
	length, next      uint16
	queries, failures uint64
}

type domainRanker struct {
	dir    string
	ctx    context.Context
	seed   maphash.Seed
	heads  [maxDomains]uint16 // 1-based chains, with full keys compared on collisions
	names  []byte
	rows   []domainCount
	file   *os.File
	writer *bufio.Writer
	end    int64
	runs   []domainRun
}

func (d *domainRanker) name(row domainCount) []byte {
	return d.names[row.offset : row.offset+uint32(row.length)]
}

func (d *domainRanker) add(name []byte, n uint64, failed bool) error {
	if len(name) > 1<<16-1 {
		return errCorrupt
	}
	h := maphash.Bytes(d.seed, name) % maxDomains
	for i := d.heads[h]; i != 0; i = d.rows[i-1].next {
		row := &d.rows[i-1]
		if bytes.Equal(d.name(*row), name) {
			row.queries += n
			if failed {
				row.failures += n
			}
			return nil
		}
	}
	if len(d.rows) == maxDomains || len(d.names)+len(name) > nameBudget {
		if err := d.spill(); err != nil {
			return err
		}
	}
	// Names come from bbolt keys (at most 32 KiB) and must be copied before
	// leaving the read transaction. Reuse the same arena across sorted runs.
	row := domainCount{offset: uint32(len(d.names)), length: uint16(len(name)), next: d.heads[h], queries: n}
	if failed {
		row.failures = n
	}
	d.names = append(reserve(d.names, len(name), nameBudget), name...)
	d.rows = append(reserve(d.rows, 1, maxDomains), row)
	d.heads[h] = uint16(len(d.rows))
	return nil
}

// Grow in a few steps up to the hard cap. Small installations need only a
// fraction of the buffers and large scans reuse them after every spill.
func reserve[T any](buf []T, extra, limit int) []T {
	if len(buf)+extra <= cap(buf) {
		return buf
	}
	next := make([]T, len(buf), min(limit, max(len(buf)+extra, 64, cap(buf)*4)))
	copy(next, buf)
	return next
}

func (d *domainRanker) close() error {
	if d.file == nil {
		return nil
	}
	return d.file.Close()
}

// Each run contains sorted, unique (name, queries, failures) rows. Merge
// equal-depth runs as we go, so neither memory nor open file handles grow
// in proportion to the number of names.
type domainRun struct {
	start, end int64
	level      int
}

func (d *domainRanker) spill() error {
	if d.file == nil {
		f, err := openRankFile(d.dir)
		if err != nil {
			return err
		}
		d.file = f
		d.writer = bufio.NewWriterSize(f, 32<<10)
	}
	slices.SortFunc(d.rows, func(a, b domainCount) int { return bytes.Compare(d.name(a), d.name(b)) })
	start := d.end
	for _, row := range d.rows {
		if err := d.write(d.name(row), row.queries, row.failures); err != nil {
			return err
		}
	}
	if err := d.writer.Flush(); err != nil {
		return err
	}
	d.runs = append(d.runs, domainRun{start, d.end, 0})
	clear(d.heads[:])
	d.names = d.names[:0]
	d.rows = d.rows[:0]
	for len(d.runs) >= mergeWidth {
		last := len(d.runs) - 1
		if d.runs[last].level != d.runs[last-mergeWidth+1].level {
			break
		}
		if err := d.compact(); err != nil {
			return err
		}
	}
	return nil
}

const headerBytes = 18

func (d *domainRanker) write(name []byte, n, fail uint64) error {
	if d.writer.Available() < headerBytes {
		if err := d.writer.Flush(); err != nil {
			return err
		}
	}
	header := be.AppendUint16(d.writer.AvailableBuffer(), uint16(len(name)))
	header = be.AppendUint64(header, n)
	header = be.AppendUint64(header, fail)
	if _, err := d.writer.Write(header); err != nil {
		return err
	}
	if _, err := d.writer.Write(name); err != nil {
		return err
	}
	d.end += int64(headerBytes + len(name))
	return nil
}

func (d *domainRanker) compact() error {
	start := d.end
	i := len(d.runs) - mergeWidth
	if err := d.merge(d.runs[i:], d.write); err != nil {
		return err
	}
	if err := d.writer.Flush(); err != nil {
		return err
	}
	d.runs = append(d.runs[:i], domainRun{start, d.end, d.runs[i].level + 1})
	return nil
}

type runReader struct {
	r                 *bufio.Reader
	name              []byte
	queries, failures uint64
}

func (s *runReader) next() error {
	h, err := s.r.Peek(headerBytes)
	if err != nil {
		if err == io.EOF && len(h) > 0 {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	length := int(be.Uint16(h))
	s.queries = be.Uint64(h[2:])
	s.failures = be.Uint64(h[10:])
	_, _ = s.r.Discard(headerBytes)
	s.name = slices.Grow(s.name[:0], length)[:length]
	if _, err := io.ReadFull(s.r, s.name); err != nil {
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return nil
}

// ReadAt on bounded sections leaves the file offset available for appending
// the merged run. Only one head per input plus the current key is live.
func (d *domainRanker) merge(runs []domainRun, emit func([]byte, uint64, uint64) error) error {
	inputs := make([]runReader, len(runs))
	for i, run := range runs {
		inputs[i].r = bufio.NewReader(io.NewSectionReader(d.file, run.start, run.end-run.start))
		if err := inputs[i].next(); err != nil {
			return err
		}
	}
	var key []byte
	for len(inputs) > 0 {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		first := inputs[0].name
		for _, in := range inputs[1:] {
			if bytes.Compare(in.name, first) < 0 {
				first = in.name
			}
		}
		key = append(key[:0], first...)
		var n, fail uint64
		for i := len(inputs) - 1; i >= 0; i-- {
			in := &inputs[i]
			if !bytes.Equal(in.name, key) {
				continue
			}
			n += in.queries
			fail += in.failures
			if err := in.next(); err == io.EOF {
				inputs[i] = inputs[len(inputs)-1]
				inputs = inputs[:len(inputs)-1]
			} else if err != nil {
				return err
			}
		}
		if err := emit(key, n, fail); err != nil {
			return err
		}
	}
	return nil
}

func (d *domainRanker) finish(s *Summary) error {
	s.Domains = make([]Count, 0, min(topLimit, len(d.rows)))
	s.Failures = []Count{}
	take := func(name []byte, n, fail uint64) error {
		s.Domains = offer(s.Domains, name, n, topLimit)
		if fail != 0 {
			s.Failures = offer(s.Failures, name, fail, topLimit)
		}
		return nil
	}
	return d.forEach(false, take)
}

// forEach emits each distinct key once. Sorted traversal also supports
// grouping client IPs by user and streaming arbitrary pages in bounded memory.
func (d *domainRanker) forEach(sorted bool, take func([]byte, uint64, uint64) error) error {
	if d.file == nil {
		if sorted {
			slices.SortFunc(d.rows, func(a, b domainCount) int { return bytes.Compare(d.name(a), d.name(b)) })
		}
		for _, row := range d.rows {
			if err := d.ctx.Err(); err != nil {
				return err
			}
			if err := take(d.name(row), row.queries, row.failures); err != nil {
				return err
			}
		}
		return nil
	}
	if err := d.spill(); err != nil {
		return err
	}
	for len(d.runs) > mergeWidth {
		if err := d.compact(); err != nil {
			return err
		}
	}
	return d.merge(d.runs, take)
}

// Avoid converting every domain to a string. Copy only entries that qualify,
// including lexicographic tie-breaking in the in-memory (unsorted) path.
func offer(top []Count, key []byte, n uint64, limit int) []Count {
	if len(top) == limit {
		last := top[limit-1]
		if n < last.Count || n == last.Count && string(key) >= last.Name {
			return top
		}
		top = top[:limit-1]
	}
	row := Count{string(key), n}
	i, _ := slices.BinarySearchFunc(top, row, compareCounts)
	return slices.Insert(top, i, row)
}

func compareCounts(a, b Count) int {
	if n := cmp.Compare(b.Count, a.Count); n != 0 {
		return n
	}
	return cmp.Compare(a.Name, b.Name)
}
