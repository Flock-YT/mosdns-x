package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	locationSettingsPath = "settings/locations"
	locationTestPath     = locationSettingsPath + "/test"
)

var (
	locationConfigBucket = []byte("location-provider")
	locationSecretKey    = []byte("sealed-key")
	locationSettingsKey  = []byte("settings")
	locationChecksumKey  = []byte("checksum")
)

type locationFields struct {
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
	AS      string `json:"as"`
	Label   string `json:"label"`
}

type locationSettings struct {
	Custom    bool              `json:"custom"`
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	Fields    locationFields    `json:"fields"`
	Prepare   string            `json:"prepare"`
	Parse     string            `json:"parse"`
	CacheDays int               `json:"cacheDays"`
}
type locationDraft struct {
	locationSettings
	Secret string `json:"secret"`
	Keep   bool   `json:"keepSecret"`
}

func (d *locationDraft) UnmarshalJSON(raw []byte) error {
	// An omitted or null selector must not reset a custom service or send
	// the test IP to the built-in provider.
	type draft locationDraft
	var v struct {
		draft
		Custom *bool `json:"custom"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || v.Custom == nil {
		return invalid("请选择归属地服务")
	}
	*d = locationDraft(v.draft)
	d.Custom = *v.Custom
	return nil
}

type locationPublic struct {
	locationSettings
	HasSecret   bool `json:"hasSecret"`
	Unavailable bool `json:"unavailable"`
}

func (s *locationSource) name() string {
	if s != nil && s.settings.Custom {
		return "custom"
	}
	return "builtin"
}

func (l *locationCache) loadSource() error {
	s := &locationSource{}
	err := l.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(locationConfigBucket)
		if b == nil {
			return nil
		}
		// The default provider is only for a new install or an explicit
		// selection. Never interpret a damaged custom selector as false.
		data := b.Get(locationSettingsKey)
		sum := sha256.Sum256(data)
		if !bytes.Equal(b.Get(locationChecksumKey), sum[:]) || json.Unmarshal(data, &s.settings) != nil || s.settings.validate() != nil {
			s.settings = locationSettings{Custom: true}
			s.blocked = true
			return nil
		}
		s.sealed = append([]byte(nil), b.Get(locationSecretKey)...)
		if s.settings.needsSecret() != (len(s.sealed) > 0) {
			s.blocked = true
		}
		return nil
	})
	if err == nil {
		l.install(s)
	}
	return err
}

func (s locationSettings) needsSecret() bool {
	if strings.Contains(s.URL, "{key}") || strings.Contains(s.Body, "{key}") || strings.Contains(s.Prepare, "{key}") {
		return true
	}
	for _, v := range s.Headers {
		if strings.Contains(v, "{key}") {
			return true
		}
	}
	return false
}

func (c *Console) openLocationSecret(s *locationSource) (string, error) {
	if len(s.sealed) == 0 {
		return "", nil
	}
	if c.tokenCipher != nil {
		key, err := c.tokenCipher.Open(nil, nil, s.sealed, []byte("location:"+s.settings.URL))
		if err == nil {
			return string(key), nil
		}
	}
	return "", invalid("归属地密钥不可用，请检查 token.key 或重新设置密钥")
}

func (c *Console) publicLocationSettings(s *locationSource) locationPublic {
	_, err := c.openLocationSecret(s)
	return locationPublic{s.settings, len(s.sealed) > 0, s.blocked || err != nil}
}

func (c *Console) draftSource(ctx context.Context, d locationDraft) (*locationSource, error) {
	prev := c.locations.source.Load()
	if !d.Custom {
		// Switching to the built-in service removes the custom credentials.
		return &locationSource{settings: locationSettings{}}, nil
	}
	if err := d.validate(); err != nil {
		return nil, err
	}
	s := &locationSource{settings: d.locationSettings}
	if d.Keep {
		if d.Secret != "" || d.URL != prev.settings.URL || len(prev.sealed) == 0 {
			return nil, invalid("地址已变化或密钥不存在，请重新输入密钥")
		}
		s.sealed = prev.sealed
		secret, err := c.openLocationSecret(s)
		if err != nil {
			return nil, err
		}
		d.Secret = secret
	}
	if d.needsSecret() != (d.Secret != "") {
		return nil, invalid("请填写密钥，并在需要的位置使用 {key} 占位符")
	}
	if d.Secret != "" {
		if len(d.Secret) > 1024 || strings.ContainsAny(d.Secret, "\r\n\x00") {
			return nil, invalid("密钥格式有误")
		}
		if c.tokenCipher == nil {
			return nil, errTokenKey
		}
		raw, _ := json.Marshal(s.settings)
		encoded, _ := json.Marshal(d.Secret)
		if len(d.Secret) >= 6 && bytes.Contains(raw, encoded[1:len(encoded)-1]) {
			return nil, invalid("请勿将密钥写入地址、模板或脚本，改用 {key}")
		}
		if !d.Keep {
			s.sealed = c.tokenCipher.Seal(nil, nil, []byte(d.Secret), []byte("location:"+d.URL))
		}
	}
	for _, source := range []string{d.Prepare, d.Parse} {
		if source != "" {
			if err := runLocationScript(ctx, source, nil, nil); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (c *Console) locationSettings(r *request) (any, error) {
	prev := c.locations.source.Load()
	if r.Method == "GET" {
		return c.publicLocationSettings(prev), nil
	}
	var d locationDraft
	if err := r.decode(&d); err != nil {
		return nil, err
	}
	s, err := c.draftSource(r.Context(), d)
	if err != nil {
		return nil, err
	}
	if err := c.replaceLocationSource(s, "更新 IP 归属地服务"); err != nil {
		return nil, err
	}
	return c.publicLocationSettings(s), nil
}

func (c *Console) clearLocationCache(r *request) (any, error) {
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if !input.Confirm {
		return nil, invalid("请先确认清空归属地缓存")
	}
	old := c.locations.source.Load()
	s := &locationSource{settings: old.settings, sealed: old.sealed, blocked: old.blocked}
	s.retryAt.Store(old.retryAt.Load())
	return nil, c.replaceLocationSource(s, "清空 IP 归属地缓存")
}

func (c *Console) replaceLocationSource(s *locationSource, action string) error {
	l := &c.locations
	l.mutation.Lock()
	defer l.mutation.Unlock()
	err := c.db.Update(func(tx *bolt.Tx) error {
		if !s.blocked {
			b, err := tx.CreateBucketIfNotExists(locationConfigBucket)
			if err != nil {
				return err
			}
			data, err := json.Marshal(s.settings)
			if err != nil {
				return err
			}
			if err = b.Put(locationSettingsKey, data); err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			if err = b.Put(locationChecksumKey, sum[:]); err != nil {
				return err
			}
			if err = b.Put(locationSecretKey, s.sealed); err != nil {
				return err
			}
		}
		for _, name := range [][]byte{locationBucket, expiryBucket} {
			if tx.Bucket(name) != nil {
				if err := tx.DeleteBucket(name); err != nil {
					return err
				}
			}
		}
		return appendAudit(tx, action, s.name())
	})
	if err == nil {
		l.install(s)
	}
	return err
}

func (c *Console) testLocation(r *request) (any, error) {
	var input struct {
		IP    string         `json:"ip"`
		Draft *locationDraft `json:"draft"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	ip := locationIP(input.IP)
	if !ip.IsValid() {
		return nil, invalid("请输入有效的公网 IP")
	}
	if input.Draft == nil {
		return nil, invalid("请选择要测试的服务")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	l := &c.locations
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-ctx.Done():
		return nil, invalid("测试超时，请稍后重试")
	}
	src, err := c.draftSource(ctx, *input.Draft)
	if err != nil {
		return nil, err
	}
	var label string
	if src.settings.Custom {
		label, err = c.fetchCustom(ctx, src, ip)
		if err != nil {
			return nil, err
		}
	} else {
		label = l.fetch(ctx, src, ip)
	}
	if label == "" {
		return nil, invalid("未获取到归属地，请检查接口或字段设置")
	}
	return map[string]string{"label": label}, nil
}
