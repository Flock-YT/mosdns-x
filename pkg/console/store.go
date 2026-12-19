// Package console owns the administrator, DoH allowlist and usage API.
package console

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/argon2"
)

var (
	controlBucket = []byte("control")
	auditBucket   = []byte("audit")
	stateKey      = []byte("v1")
	errCorrupt    = errors.New("console.db is damaged or incompatible")
	errPassword   = errors.New("管理员密码须为 12 到 256 字节，不能仅包含空白字符")
)

type client struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
}

type credential struct {
	Client client
	Digest [sha256.Size]byte
}

type config struct {
	Password []byte
	Settings dnsstats.Settings
	Clients  map[string]credential
}

type binding struct {
	id       string
	enabled  bool
	lastSeen *atomic.Int64
}

// A published snapshot is immutable except for the best-effort lastSeen clock.
// Queries never access the database, wait for admin writes or copy the allowlist.
type snapshot struct {
	config
	byDigest map[[sha256.Size]byte]binding
}

type Console struct {
	db               *bolt.DB
	stats            *dnsstats.Store
	publicURL        string
	router           *http.ServeMux
	current          atomic.Pointer[snapshot]
	write            sync.Mutex
	sessions         sessions
	lastAuditFailure atomic.Int64
}

func randomToken() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func validPassword(password []byte) bool {
	return len(password) >= 12 && len(password) <= 256 && utf8.Valid(password) &&
		!bytes.ContainsAny(password, "\r\n") && len(bytes.TrimSpace(password)) != 0
}

// The v1 record stores a random 16-byte salt followed by the Argon2id result.
// Change the record version before changing the cost parameters.
func passwordHash(password, salt []byte) []byte {
	return argon2.IDKey(password, salt, 2, 32*1024, 1, 32)
}

func newPassword(password []byte) []byte {
	var salt [16]byte
	rand.Read(salt[:])
	return append(salt[:], passwordHash(password, salt[:])...)
}

func (c *Console) matches(password string) bool {
	stored := c.current.Load().Password
	return validPassword([]byte(password)) && subtle.ConstantTimeCompare(
		stored[16:], passwordHash([]byte(password), stored[:16])) == 1
}

func openDB(dir string, init bool) (*bolt.DB, bool, error) {
	if init {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, false, err
		}
	}
	path := filepath.Join(dir, "console.db")
	info, err := os.Lstat(path)
	create := init && errors.Is(err, os.ErrNotExist)
	if !create {
		if err != nil {
			return nil, false, fmt.Errorf("initialize the administrator password before starting the console: %w", err)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, false, errCorrupt
		}
	}
	opts := &bolt.Options{
		Timeout: time.Second,
		OpenFile: func(path string, flags int, mode os.FileMode) (*os.File, error) {
			if create {
				return os.OpenFile(path, flags|os.O_EXCL, mode)
			}
			return os.OpenFile(path, flags&^os.O_CREATE, mode)
		},
	}
	db, err := bolt.Open(path, 0600, opts)
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, false, fmt.Errorf("stop the running console before changing its database offline: %w", err)
	}
	return db, create, err
}

// SetPassword initializes a new database or resets an existing administrator
// offline. Opening an existing store must never reinitialize a broken allowlist.
func SetPassword(dir string, password []byte) (err error) {
	if !validPassword(password) {
		return errPassword
	}
	db, create, err := openDB(dir, true)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var cfg config
	action := "重置管理员密码"
	if create {
		action = "初始化管理员"
		cfg.Settings = dnsstats.Settings{LogDays: 7, StatsDays: 30, LogEnabled: true}
		cfg.Clients = make(map[string]credential)
	} else {
		cfg, err = readConfig(db)
		if err != nil {
			return err
		}
	}
	cfg.Password = newPassword(password)
	return saveConfig(db, cfg, action, "本机命令行")
}

func readConfig(db *bolt.DB) (cfg config, err error) {
	err = db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(controlBucket)
		if b == nil || tx.Bucket(auditBucket) == nil {
			return errCorrupt
		}
		record := b.Get(stateKey)
		if len(record) <= sha256.Size {
			return errCorrupt
		}
		data := record[sha256.Size:]
		sum := sha256.Sum256(data)
		if !bytes.Equal(sum[:], record[:sha256.Size]) || json.Unmarshal(data, &cfg) != nil {
			return errCorrupt
		}
		if len(cfg.Password) != 48 || cfg.Clients == nil || !validSettings(cfg.Settings) {
			return errCorrupt
		}
		return nil
	})
	return cfg, err
}

// The checksum covers the entire v1 control record, including enabled flags.
// bbolt protects transaction metadata, but doesn't checksum leaf values.
func saveConfig(db *bolt.DB, cfg config, action, detail string) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(data)
	return db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(controlBucket)
		if err != nil {
			return err
		}
		if err = b.Put(stateKey, append(hash[:], data...)); err != nil {
			return err
		}
		if action == "" {
			return nil
		}
		return appendAudit(tx, action, detail)
	})
}

type auditEntry struct {
	Time   int64  `json:"time"`
	Action string `json:"action"`
	Detail string `json:"detail"`
}

func appendAudit(tx *bolt.Tx, action, detail string) error {
	const maxEntries = 500
	b, err := tx.CreateBucketIfNotExists(auditBucket)
	if err != nil {
		return err
	}
	n, err := b.NextSequence()
	if err != nil {
		return err
	}
	if n > maxEntries {
		if err = b.Delete(binary.BigEndian.AppendUint64(nil, n-maxEntries)); err != nil {
			return err
		}
	}
	data, err := json.Marshal(auditEntry{time.Now().Unix(), action, detail})
	if err != nil {
		return err
	}
	return b.Put(binary.BigEndian.AppendUint64(nil, n), data)
}

// For login, logout and data cleanup only. A full disk must not lock the
// administrator out of the tools needed to free space. Configuration changes
// still require the audit and the new policy to commit in the same transaction.
func (c *Console) audit(action, detail string) {
	if err := c.db.Update(func(tx *bolt.Tx) error { return appendAudit(tx, action, detail) }); err != nil {
		c.lastAuditFailure.Store(time.Now().Unix())
	}
}

func newSnapshot(cfg config, prev *snapshot) (*snapshot, error) {
	s := &snapshot{config: cfg, byDigest: make(map[[sha256.Size]byte]binding, len(cfg.Clients))}
	for id, record := range cfg.Clients {
		if id == "" || record.Client.ID != id || record.Client.Name == "" || record.Digest == [sha256.Size]byte{} {
			return nil, errCorrupt
		}
		if _, duplicate := s.byDigest[record.Digest]; duplicate {
			return nil, errCorrupt
		}
		var seen *atomic.Int64
		if prev != nil {
			seen = prev.byDigest[record.Digest].lastSeen
		}
		if seen == nil {
			seen = new(atomic.Int64)
			seen.Store(record.Client.LastSeen)
		}
		s.byDigest[record.Digest] = binding{id, record.Client.Enabled, seen}
	}
	return s, nil
}

func (s *snapshot) client(rec credential) client {
	v := rec.Client
	v.LastSeen = s.byDigest[rec.Digest].lastSeen.Load()
	return v
}

// Called under the write mutex. Persist last-use times opportunistically on
// configuration changes and graceful shutdown, never from the DNS path.
func (s *snapshot) clone() config {
	cfg := s.config
	cfg.Clients = maps.Clone(cfg.Clients)
	for id, rec := range cfg.Clients {
		rec.Client = s.client(rec)
		cfg.Clients[id] = rec
	}
	return cfg
}

// commit is serialized with other admin writes. A failed transaction leaves
// both the live credentials and the active statistics settings untouched.
func (c *Console) commit(cfg config, action, detail string) error {
	prev := c.current.Load()
	next, err := newSnapshot(cfg, prev)
	if err != nil {
		return err
	}
	persist := func() error { return saveConfig(c.db, cfg, action, detail) }
	if prev.Settings != cfg.Settings {
		err = c.stats.UpdateSettings(cfg.Settings, persist)
	} else {
		err = persist()
	}
	if err != nil {
		return err
	}
	c.current.Store(next)
	return nil
}

func Open(dir, publicURL string) (*Console, error) {
	db, _, err := openDB(dir, false)
	if err != nil {
		return nil, err
	}
	cfg, err := readConfig(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	s, err := newSnapshot(cfg, nil)
	if err != nil {
		db.Close()
		return nil, err
	}
	stats, err := dnsstats.Open(filepath.Join(dir, "statistics"), cfg.Settings)
	if err != nil {
		db.Close()
		return nil, err
	}
	c := &Console{db: db, stats: stats, publicURL: strings.TrimSuffix(publicURL, "/")}
	c.current.Store(s)
	c.routes()
	return c, nil
}

func (c *Console) Stats() *dnsstats.Store { return c.stats }

func (c *Console) Close() error {
	c.write.Lock()
	defer c.write.Unlock()
	s := c.current.Load()
	cfg := s.clone()
	var err error
	if !maps.Equal(cfg.Clients, s.Clients) {
		err = saveConfig(c.db, cfg, "", "")
	}
	return errors.Join(err, c.db.Close(), c.stats.Close())
}

// Authorize checks the exact, case-sensitive encoding sent by the client.
func (c *Console) Authorize(token string) (string, bool) {
	if len(token) != 43 {
		return "", false
	}
	b := c.current.Load().byDigest[sha256.Sum256([]byte(token))]
	if !b.enabled {
		return "", false
	}
	return b.id, true
}

// Seen marks only a well-formed query that used the current credential.
// An in-flight query must not mark a replacement link as already in use.
func (c *Console) Seen(id, token string) {
	b := c.current.Load().byDigest[sha256.Sum256([]byte(token))]
	if b.enabled && b.id == id {
		now := time.Now().Unix()
		if old := b.lastSeen.Load(); old < now {
			b.lastSeen.CompareAndSwap(old, now)
		}
	}
}
