package console

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	apiPath    = "/api/v1/"
	cookieName = "mosdns_session"
	sessionTTL = 12 * time.Hour
)

type session struct {
	token        [sha256.Size]byte
	csrf, origin string
	expires      time.Time
}

type sessions struct {
	mu     sync.Mutex
	active map[[sha256.Size]byte]session
	// Password checks are serialized by Console.write, including failed attempts.
	attempts int
	window   time.Time
}

type apiError struct {
	status int
	text   string
}

func (e *apiError) Error() string { return e.text }
func invalid(msg string) error    { return &apiError{400, msg} }

type request struct {
	*http.Request
	w       http.ResponseWriter
	origin  string
	session session
	body    []byte
}

func (r *request) decode(dest any) error {
	d := json.NewDecoder(bytes.NewReader(r.body))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return invalid("请求格式有误，请检查后重试")
	}
	return nil
}

type endpoint func(*request) (any, error)

func (c *Console) routes() {
	c.router = http.NewServeMux()
	add := func(method, path string, handler endpoint) {
		c.router.HandleFunc(method+" "+apiPath+path, func(w http.ResponseWriter, r *http.Request) {
			result, err := c.dispatch(&request{Request: r, w: w}, handler)
			reply(w, result, err)
		})
	}
	add("GET", "session", c.getSession)
	add("POST", "login", c.login)
	add("POST", "logout", c.logout)
	add("POST", "password", c.password)
	add("GET", "users", c.listUsers)
	add("POST", "users", c.editUser)
	add("PATCH", "users/{id}", c.editUser)
	add("POST", "users/{id}/reset", c.editUser)
	add("POST", "users/{id}/reveal", c.revealLink)
	add("DELETE", "users/{id}", c.editUser)
	add("GET", "settings", c.settings)
	add("PUT", "settings", c.settings)
	add("POST", "clear", c.clear)
	add("GET", "audit", c.getAudit)
	add("GET", "summary", c.usage)
	add("GET", "logs", c.usage)
	c.router.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		reply(w, nil, &apiError{404, "未找到该接口"})
	})
}

func reply(w http.ResponseWriter, result any, err error) {
	if err != nil {
		e := &apiError{500, "操作未完成，请检查存储空间和文件权限"}
		var public *apiError
		if errors.As(err, &public) {
			e = public
		}
		w.WriteHeader(e.status)
		result = map[string]string{"error": e.text}
	}
	if result == nil {
		result = struct{}{}
	}
	_ = json.NewEncoder(w).Encode(result)
}

func (c *Console) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.router.ServeHTTP(w, r)
}

// Direct management is local only. A loopback reverse proxy must preserve Host
// and replace (not append to) X-Forwarded-Proto with its external scheme.
func requestOrigin(r *http.Request) string {
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	localProxy := err == nil && peer.Addr().Unmap().IsLoopback()
	if r.TLS != nil || (localProxy && r.Header.Get("X-Forwarded-Proto") == "https") {
		return "https://" + r.Host
	}
	addr, _ := netip.ParseAddr(strings.Trim(host, "[]"))
	if !addr.Unmap().IsLoopback() && !strings.EqualFold(host, "localhost") {
		return ""
	}
	return "http://" + r.Host
}

func (c *Console) dispatch(r *request, handler endpoint) (any, error) {
	r.origin = requestOrigin(r.Request)
	if r.origin == "" {
		return nil, &apiError{403, "远程管理需使用 HTTPS，请检查代理设置"}
	}
	mutating := r.Method != "GET" && r.Method != "HEAD"
	if mutating {
		if origins := r.Header.Values("Origin"); len(origins) != 1 || origins[0] != r.origin {
			return nil, &apiError{403, "请求来源不匹配，请检查管理地址和代理设置"}
		}
		body, err := io.ReadAll(http.MaxBytesReader(r.w, r.Body, 8192))
		if err != nil {
			return nil, invalid("请求过大或内容不完整")
		}
		if len(body) > 0 {
			kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || kind != "application/json" {
				return nil, &apiError{415, "请使用 JSON 请求"}
			}
		}
		r.body = body
		// Read bounded request bodies before serializing admin operations.
		// A queued mutation is re-authorized after a password change or logout.
		c.write.Lock()
		defer c.write.Unlock()
	}
	if r.Pattern != "POST "+apiPath+"login" {
		cookie, err := r.Cookie(cookieName)
		if err != nil {
			return nil, &apiError{401, "请先登录"}
		}
		token := sha256.Sum256([]byte(cookie.Value))
		c.sessions.mu.Lock()
		s, ok := c.sessions.active[token]
		c.sessions.mu.Unlock()
		if !ok || !time.Now().Before(s.expires) || s.origin != r.origin {
			return nil, &apiError{401, "登录已失效，请重新登录"}
		}
		if mutating && subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			return nil, &apiError{403, "安全验证失败，请刷新后重试"}
		}
		r.session = s
	}
	return handler(r)
}

func (r *request) setCookie(value string) {
	maxAge := int(sessionTTL / time.Second)
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(r.w, &http.Cookie{
		Name: cookieName, Value: value, Path: apiPath, MaxAge: maxAge,
		HttpOnly: true, Secure: strings.HasPrefix(r.origin, "https://"), SameSite: http.SameSiteStrictMode,
	})
}

func (c *Console) getSession(r *request) (any, error) {
	return map[string]string{"csrf": r.session.csrf, "publicURL": c.publicURL}, nil
}

// One global budget for the single administrator. Forwarding headers cannot
// multiply the allowed number of attempts or the memory used to verify hashes.
func (c *Console) checkPassword(r *request, value string, login bool) error {
	s := &c.sessions
	if time.Since(s.window) >= time.Minute {
		s.window = time.Now()
		s.attempts = 0
	}
	if s.attempts >= 5 {
		r.w.Header().Set("Retry-After", "60")
		return &apiError{429, "尝试次数过多，请一分钟后重试"}
	}
	if c.matches(value) {
		s.attempts = 0
		return nil
	}
	s.attempts++
	if login {
		c.audit("登录失败", "管理员密码错误")
		return &apiError{401, "管理员密码不正确"}
	}
	c.audit("更改密码失败", "当前密码错误")
	return invalid("当前密码不正确")
}

func (c *Console) login(r *request) (any, error) {
	var body struct {
		Password string `json:"password"`
	}
	if err := r.decode(&body); err != nil {
		return nil, err
	}
	if err := c.checkPassword(r, body.Password, true); err != nil {
		return nil, err
	}
	c.audit("管理员登录", "管理控制台")

	token := randomToken()
	now := time.Now()
	r.session = session{sha256.Sum256([]byte(token)), randomToken(), r.origin, now.Add(sessionTTL)}
	s := &c.sessions
	s.mu.Lock()
	if s.active == nil {
		s.active = make(map[[sha256.Size]byte]session)
	}
	var oldest session
	for id, entry := range s.active {
		if !entry.expires.After(now) {
			delete(s.active, id)
		} else if oldest.expires.IsZero() || entry.expires.Before(oldest.expires) {
			oldest = entry
		}
	}
	if len(s.active) >= 32 {
		delete(s.active, oldest.token)
	}
	s.active[r.session.token] = r.session
	s.mu.Unlock()
	r.setCookie(token)
	return c.getSession(r)
}

func (c *Console) logout(r *request) (any, error) {
	c.sessions.mu.Lock()
	delete(c.sessions.active, r.session.token)
	c.sessions.mu.Unlock()
	r.setCookie("")
	c.audit("退出登录", "当前会话已注销")
	return nil, nil
}

func (c *Console) password(r *request) (any, error) {
	var body struct {
		Current string `json:"currentPassword"`
		New     string `json:"newPassword"`
	}
	if err := r.decode(&body); err != nil {
		return nil, err
	}
	if !validPassword([]byte(body.New)) {
		return nil, invalid(errPassword.Error())
	}
	if err := c.checkPassword(r, body.Current, false); err != nil {
		return nil, err
	}
	cfg := c.current.Load().clone()
	cfg.Password = newPassword([]byte(body.New))
	if err := c.commit(cfg, "更改管理员密码", "已注销所有会话"); err != nil {
		return nil, err
	}
	c.sessions.mu.Lock()
	clear(c.sessions.active)
	c.sessions.mu.Unlock()
	r.setCookie("")
	return nil, nil
}
