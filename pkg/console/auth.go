package console

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Credentials are supplied at startup and never form part of the store snapshot.
type Credentials struct {
	Username, Password, PasswordHash string
}

type administrator struct {
	username string
	passwordVerifier
}

type passwordVerifier struct {
	memory, iterations uint32
	parallelism        uint8
	salt, digest       []byte
}

var errPassword = errors.New("管理员密码须为 12 到 256 字节的单行文本，不能仅包含空白字符")

func validPassword(password []byte) bool {
	return len(password) >= 12 && len(password) <= 256 && utf8.Valid(password) &&
		!bytes.ContainsAny(password, "\r\n") && len(bytes.TrimSpace(password)) != 0
}

func (v passwordVerifier) derive(password []byte, size uint32) []byte {
	return argon2.IDKey(password, v.salt, v.iterations, v.memory, v.parallelism, size)
}

func (v passwordVerifier) header() string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d", argon2.Version, v.memory, v.iterations, v.parallelism)
}

func newPassword(password []byte) (passwordVerifier, error) {
	if !validPassword(password) {
		return passwordVerifier{}, errPassword
	}
	v := passwordVerifier{memory: 32 * 1024, iterations: 2, parallelism: 1, salt: make([]byte, 16)}
	rand.Read(v.salt)
	v.digest = v.derive(password, 32)
	return v, nil
}

// HashPassword generates a PHC string for console.password_hash.
func HashPassword(password []byte) (string, error) {
	v, err := newPassword(password)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding
	return v.header() + "$" + enc.EncodeToString(v.salt) + "$" + enc.EncodeToString(v.digest), nil
}

func parsePasswordHash(hash string) (passwordVerifier, error) {
	invalid := errors.New("invalid console.password_hash, generate it with mosdns hash-password")
	if len(hash) > 256 || strings.ContainsAny(hash, "\r\n") {
		return passwordVerifier{}, invalid
	}
	fields := strings.Split(hash, "$")
	if len(fields) != 6 {
		return passwordVerifier{}, invalid
	}
	// Bound the work per login before allowing any parameters to reach Argon2.
	var v passwordVerifier
	_, err := fmt.Sscanf(fields[3], "m=%d,t=%d,p=%d", &v.memory, &v.iterations, &v.parallelism)
	if err != nil || strings.Join(fields[:4], "$") != v.header() ||
		v.memory < 8*1024 || v.memory > 128*1024 || v.iterations < 1 || v.iterations > 6 ||
		v.parallelism < 1 || v.parallelism > 8 {
		return passwordVerifier{}, invalid
	}
	enc := base64.RawStdEncoding.Strict()
	v.salt, err = enc.DecodeString(fields[4])
	if err != nil || len(v.salt) < 8 || len(v.salt) > 64 {
		return passwordVerifier{}, invalid
	}
	v.digest, err = enc.DecodeString(fields[5])
	if err != nil || len(v.digest) < 16 || len(v.digest) > 64 {
		return passwordVerifier{}, invalid
	}
	return v, nil
}

func (cfg Credentials) administrator() (administrator, error) {
	a := administrator{username: cfg.Username}
	if a.username == "" {
		a.username = "root"
	}
	if !utf8.ValidString(a.username) || strings.TrimSpace(a.username) != a.username || strings.ContainsFunc(a.username, unicode.IsControl) {
		return administrator{}, errors.New("invalid console.username")
	}
	if (cfg.Password == "") == (cfg.PasswordHash == "") {
		return administrator{}, errors.New("set exactly one of console.password and console.password_hash")
	}
	var err error
	if cfg.Password != "" {
		a.passwordVerifier, err = newPassword([]byte(cfg.Password))
	} else {
		a.passwordVerifier, err = parsePasswordHash(cfg.PasswordHash)
	}
	return a, err
}

func (a administrator) matches(username, password string) bool {
	if !validPassword([]byte(password)) {
		return false
	}
	match := subtle.ConstantTimeCompare(a.digest, a.derive([]byte(password), uint32(len(a.digest))))
	return match == 1 && username == a.username
}
