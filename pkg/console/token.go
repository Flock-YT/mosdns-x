package console

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"

	bolt "go.etcd.io/bbolt"
)

const tokenKeyFile = "token.key"

var errTokenKey = &apiError{503, "无法读取链接密钥，请恢复原 token.key 文件并重启服务"}

func validToken(token string) bool {
	if len(token) < 8 || len(token) > 128 {
		return false
	}
	for i := range len(token) {
		c := token[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// The database is locked before loading the key. Never generate a replacement
// for a missing key while the database still has encrypted credentials.
func loadTokenCipher(dir string, users map[string]credential, db *bolt.DB) (cipher.AEAD, error) {
	path := filepath.Join(dir, tokenKeyFile)
	var sample credential
	for _, rec := range users {
		if rec.SealedToken != "" {
			sample = rec
			break
		}
	}
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && sample.SealedToken == "" {
		// The panel can store a provider secret even with no DoH users.
		var needsKey bool
		if err := db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket(locationConfigBucket)
			needsKey = b != nil && len(b.Get(locationSecretKey)) != 0
			return nil
		}); err != nil {
			return nil, err
		}
		if needsKey {
			return nil, errTokenKey
		}
		key = make([]byte, 32)
		rand.Read(key)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		_, err = f.Write(key)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
	} else if err != nil || len(key) != 32 {
		return nil, errTokenKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	if sample.SealedToken != "" {
		if _, err := sample.openToken(aead); err != nil {
			return nil, errTokenKey
		}
	}
	return aead, nil
}

func (rec credential) openToken(aead cipher.AEAD) (string, error) {
	if aead == nil {
		return "", errTokenKey
	}
	if rec.SealedToken == "" {
		return "", &apiError{409, "此链接没有可读取的 Token，请更换 Token"}
	}
	data, err := base64.StdEncoding.DecodeString(rec.SealedToken)
	if err != nil {
		return "", errTokenKey
	}
	plain, err := aead.Open(nil, nil, data, []byte(rec.User.ID))
	if err != nil || sha256.Sum256(plain) != rec.Digest {
		return "", errTokenKey
	}
	return string(plain), nil
}

func (c *Console) setToken(rec *credential, token string) error {
	if c.tokenCipher == nil {
		return errTokenKey
	}
	if !validToken(token) {
		return invalid("Token 须为 8 到 128 个字符，仅可使用英文字母、数字、短横线和下划线")
	}
	digest := sha256.Sum256([]byte(token))
	if digest == rec.Digest {
		return invalid("新 Token 不能与当前 Token 相同")
	}
	if _, exists := c.current.Load().byDigest[digest]; exists {
		return &apiError{409, "该 Token 已被使用，请换一个"}
	}
	rec.Digest = digest
	sealed := c.tokenCipher.Seal(nil, nil, []byte(token), []byte(rec.User.ID))
	rec.SealedToken = base64.StdEncoding.EncodeToString(sealed)
	return nil
}
