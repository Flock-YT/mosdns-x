// Package console owns the administrator, DoH allowlist and usage API.
package console

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	"github.com/pmkol/mosdns-x/pkg/runtimehistory"
	bolt "go.etcd.io/bbolt"
)

var (
	controlBucket = []byte("control")
	auditBucket   = []byte("audit")
	stateKey      = []byte("v3")
	errCorrupt    = errors.New("console.db is damaged or incompatible, check console.data_dir or select a new empty directory")
)

type user struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	CreatedAt int64  `json:"createdAt"`
	LastSeen  int64  `json:"lastSeen"`
}

type credential struct {
	User        user
	Digest      [sha256.Size]byte
	SealedToken string
}

type config struct {
	Settings     dnsstats.Settings
	Users        map[string]credential
	GenericLogin bool `json:",omitempty"`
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

// Server is the read-only description of one configured DNS service.
type Server struct {
	ID     string `json:"serverId"`
	Name   string `json:"name"`
	HasDoH bool   `json:"hasDoH"`
}

// Listener contains only the binding information shown to an administrator.
type Listener struct {
	ServerID     string `json:"serverId,omitempty"`
	Protocol     string `json:"protocol,omitempty"`
	Service      string `json:"service"`
	Network      string `json:"network"`
	Addr         string `json:"addr"`
	ReverseProxy bool   `json:"reverseProxy,omitempty"`
	PanelMode    string `json:"panelMode,omitempty"`
}

type Console struct {
	history          *runtimehistory.Store
	locations        locationCache
	admin            administrator
	db               *bolt.DB
	stats            *dnsstats.Store
	publicURL        string
	listeners        []Listener
	servers          []Server
	tokenCipher      cipher.AEAD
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

func openControlDB(dir string, allowCreate bool) (*bolt.DB, bool, error) {
	if allowCreate {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, false, err
		}
	}
	path := filepath.Join(dir, "console.db")
	info, err := os.Lstat(path)
	create := errors.Is(err, os.ErrNotExist)
	if create {
		if !allowCreate {
			return nil, false, errors.New("console.db missing: check console.data_dir or initialize users and collection settings in the Web UI before switching to dns_only")
		}
		// A missing database alongside existing data may mean a broken mount.
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, false, err
		}
		if len(entries) != 0 {
			return nil, false, errors.New("console.db missing in non-empty console.data_dir, check the data directory or restore a backup")
		}
	} else if err != nil {
		return nil, false, err
	} else if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, false, errCorrupt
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
		return nil, false, fmt.Errorf("console.db is already in use: %w", err)
	}
	return db, create, err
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
		if cfg.Users == nil || !validSettings(cfg.Settings) {
			return errCorrupt
		}
		return nil
	})
	return cfg, err
}

// The checksum covers the entire v3 control record, including enabled flags.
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

// For actions that do not change the configuration. A full disk must not lock the
// administrator out of the tools needed to free space. Configuration changes
// still require the audit and the new policy to commit in the same transaction.
func (c *Console) audit(action, detail string) {
	if err := c.db.Update(func(tx *bolt.Tx) error { return appendAudit(tx, action, detail) }); err != nil {
		c.lastAuditFailure.Store(time.Now().Unix())
	}
}

func newSnapshot(cfg config, prev *snapshot) (*snapshot, error) {
	s := &snapshot{config: cfg, byDigest: make(map[[sha256.Size]byte]binding, len(cfg.Users))}
	for id, record := range cfg.Users {
		if id == "" || record.User.ID != id || record.User.Name == "" || record.Digest == [sha256.Size]byte{} {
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
			seen.Store(record.User.LastSeen)
		}
		s.byDigest[record.Digest] = binding{id, record.User.Enabled, seen}
	}
	return s, nil
}

func (s *snapshot) user(rec credential) user {
	v := rec.User
	v.LastSeen = s.byDigest[rec.Digest].lastSeen.Load()
	return v
}

// Called under the write mutex. Persist last-use times opportunistically on
// configuration changes and graceful shutdown, never from the DNS path.
func (s *snapshot) clone() config {
	cfg := s.config
	cfg.Users = maps.Clone(cfg.Users)
	for id, rec := range cfg.Users {
		rec.User = s.user(rec)
		cfg.Users[id] = rec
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

func Open(dir, publicURL string, credentials Credentials, listeners ...Listener) (*Console, error) {
	return OpenWithServers(dir, publicURL, credentials, nil, listeners...)
}

const statisticsDir = "statistics-v2"

// OpenWithServers shares the management database with previous versions,
// but never interprets their unscoped query records as server-specific data.
func OpenWithServers(dir, publicURL string, credentials Credentials, servers []Server, listeners ...Listener) (*Console, error) {
	if len(servers) > 0 && !slices.ContainsFunc(servers, func(s Server) bool { return s.HasDoH }) {
		publicURL = ""
	}
	admin, err := credentials.administrator()
	if err != nil {
		return nil, err
	}
	c, err := openState(dir, true)
	if err != nil {
		return nil, err
	}
	c.admin, c.publicURL = admin, strings.TrimSuffix(publicURL, "/")
	c.listeners, c.servers = listeners, slices.Clone(servers)
	c.routes()
	return c, nil
}

// OpenDNS reuses a provisioned allowlist and statistics policy. It never
// provisions an empty database, loads secrets or installs management routes.
func OpenDNS(dir string) (*Console, error) {
	return openState(dir, false)
}

func openState(dir string, panel bool) (*Console, error) {
	db, created, err := openControlDB(dir, panel)
	if err != nil {
		return nil, err
	}
	var cfg config
	if created {
		cfg.Settings = dnsstats.Settings{LogDays: 7, StatsDays: 30, LogEnabled: true}
		cfg.Users = make(map[string]credential)
		err = saveConfig(db, cfg, "初始化控制台", "创建空白名单")
	} else {
		cfg, err = readConfig(db)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	s, err := newSnapshot(cfg, nil)
	if err != nil {
		db.Close()
		return nil, err
	}
	// A lost encryption key must not interrupt digest-based DNS access.
	var tokenCipher cipher.AEAD
	if panel {
		tokenCipher, err = loadTokenCipher(dir, cfg.Users, db)
		if err != nil && !errors.Is(err, errTokenKey) {
			db.Close()
			return nil, err
		}
	}
	stats, err := dnsstats.Open(filepath.Join(dir, statisticsDir), cfg.Settings)
	if err != nil {
		db.Close()
		return nil, err
	}
	c := &Console{db: db, stats: stats, tokenCipher: tokenCipher}
	if err := c.locations.init(db, panel); err != nil {
		return nil, errors.Join(err, stats.Close(), db.Close())
	}
	c.current.Store(s)
	return c, nil
}

func (c *Console) Stats() *dnsstats.Store { return c.stats }

func (c *Console) Close() error {
	c.write.Lock()
	defer c.write.Unlock()
	s := c.current.Load()
	cfg := s.clone()
	var err error
	if !maps.Equal(cfg.Users, s.Users) {
		err = saveConfig(c.db, cfg, "", "")
	}
	c.locations.close()
	return errors.Join(err, c.stats.Close(), c.db.Close())
}

// Authorize checks the exact, case-sensitive encoding of the supplied token.
func (c *Console) Authorize(token string) (string, bool) {
	if !validToken(token) {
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
