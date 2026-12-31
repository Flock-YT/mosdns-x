// Package pluginstate persists reconstructible plugin caches independently of
// the management database. Only startup, background and shutdown tasks use Bolt.
package pluginstate

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Store is shared by all plugins in a single Mosdns instance.
type Store struct {
	db *bolt.DB
}

func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("missing plugin state directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "plugins.db")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, errors.New("invalid plugins.db file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Path() string { return s.db.Path() }

// Fingerprint separates cache semantics without persisting configuration
// strings such as provider URLs and their credentials.
func Fingerprint(parts ...any) string {
	b, err := json.Marshal(parts)
	if err != nil {
		panic(err) // Only fixed strings, booleans and integers are used here.
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// LegacyName implements the original three filename conventions.
func LegacyName(prefix, tag string) string {
	var b strings.Builder
	for _, r := range tag {
		if b.Len() >= 64 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if base == "" {
		base = "plugin"
	}
	return fmt.Sprintf("%s_%s_%x.json", prefix, base, sha256.Sum256([]byte(tag)))
}

// ReadLegacy never creates the old directory or changes a snapshot. Refuse
// symlinks and special files, including FIFOs that could block startup.
func ReadLegacy(path string, dest any) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	const limit = 384 << 20
	if !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > limit {
		return errors.New("invalid plugin snapshot type or size")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(fi, opened) {
		return errors.New("plugin snapshot changed while opening")
	}
	r := &io.LimitedReader{R: f, N: limit + 1}
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if dec.Decode(dest) != nil || dec.Decode(new(any)) != io.EOF || r.N == 0 {
		return errors.New("invalid plugin snapshot JSON")
	}
	return nil
}

// Row holds an individual encoded record. A nil value removes a key.
type Row struct {
	Key   string
	Value []byte
}

func Encode(key string, value any) (Row, error) {
	b, err := json.Marshal(value)
	return Row{Key: key, Value: b}, err
}

type Table struct {
	db                *bolt.DB
	name, fingerprint []byte
}

var (
	versionKey     = []byte("version")
	version        = []byte{1}
	migrationKey   = []byte("migration")
	fingerprintKey = []byte("fingerprint")
	rowsKey        = []byte("records")
	errInvalid     = errors.New("invalid or incompatible plugin state")
)

// Bind consumes a legacy snapshot only on the first initialization of a type
// and tag. A changed configuration starts cold, never replaying old JSON.
// A rejected legacy snapshot returns a usable empty table and a warning.
// Database failures return a nil table. In either case DNS can keep running.
func (s *Store) Bind(kind, tag, fingerprint string, legacy func() ([]Row, error)) (*Table, error) {
	if kind == "" || tag == "" || fingerprint == "" || strings.ContainsRune(kind, 0) {
		return nil, errInvalid
	}
	t := &Table{db: s.db, name: []byte(kind + "\x00" + tag), fingerprint: []byte(fingerprint)}
	var first, ready bool
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(t.name)
		first = b == nil
		if first {
			return nil
		}
		if string(b.Get(versionKey)) != string(version) || b.Get(migrationKey) == nil ||
			b.Get(fingerprintKey) == nil || b.Bucket(rowsKey) == nil {
			return errInvalid
		}
		ready = string(b.Get(fingerprintKey)) == fingerprint
		return nil
	})
	if err != nil {
		return nil, err
	}
	if ready {
		return t, nil
	}
	// Decode outside the writer transaction. A malformed snapshot must not
	// partially populate either the table or the in-memory cache.
	var rows []Row
	var warning error
	status := "absent"
	if first && legacy != nil {
		var err error
		rows, err = legacy()
		switch {
		case err == nil:
			status = "imported"
		case errors.Is(err, os.ErrNotExist):
			rows = nil
		default:
			rows, warning, status = nil, err, "rejected"
		}
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(t.name)
		if first {
			var err error
			b, err = tx.CreateBucket(t.name)
			if err != nil {
				return err
			}
			if err := b.Put(versionKey, version); err != nil {
				return err
			}
			if err := b.Put(migrationKey, []byte(status)); err != nil {
				return err
			}
		} else {
			if err := b.DeleteBucket(rowsKey); err != nil {
				return err
			}
		}
		if err := b.Put(fingerprintKey, t.fingerprint); err != nil {
			return err
		}
		dst, err := b.CreateBucket(rowsKey)
		if err != nil {
			return err
		}
		return apply(dst, rows)
	})
	if err != nil {
		return nil, err
	}
	return t, warning
}

func (t *Table) bucket(tx *bolt.Tx) (*bolt.Bucket, error) {
	b := tx.Bucket(t.name)
	if b == nil || string(b.Get(fingerprintKey)) != string(t.fingerprint) || b.Bucket(rowsKey) == nil {
		return nil, errInvalid
	}
	return b.Bucket(rowsKey), nil
}

// Read visits rows in key order. Data borrows storage from the transaction.
func (t *Table) Read(fn func(key string, data []byte) error) error {
	return t.db.View(func(tx *bolt.Tx) error {
		b, err := t.bucket(tx)
		if err != nil {
			return err
		}
		return b.ForEach(func(k, v []byte) error { return fn(string(k), v) })
	})
}

func apply(b *bolt.Bucket, rows []Row) error {
	// Inserting out-of-order keys into an empty Bolt bucket can require a
	// quadratic number of moves during a large, atomic legacy import.
	slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Key, b.Key) })
	b.FillPercent = .85
	for _, r := range rows {
		var err error
		if r.Value == nil {
			err = b.Delete([]byte(r.Key))
		} else {
			err = b.Put([]byte(r.Key), r.Value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *Table) write(rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	return t.db.Update(func(tx *bolt.Tx) error {
		b, err := t.bucket(tx)
		if err != nil {
			return err
		}
		return apply(b, rows)
	})
}
