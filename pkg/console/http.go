package console

import (
	"bytes"
	"context"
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

	"github.com/pmkol/mosdns-x/pkg/reverseproxy"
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
			// The client needs the current login page before it renders a signed-out
			// view, including when a session expires on an unrelated request.
			var apiErr *apiError
			if path == "session" || path == "logout" || (errors.As(err, &apiErr) && apiErr.status == http.StatusUnauthorized) {
				style := "default"
				if c.current.Load().GenericLogin {
					style = "generic"
				}
				w.Header().Set("X-Login-Style", style)
			}
			reply(w, result, err)
		})
	}
	add("GET", "session", c.getSession)
	add("POST", "login", c.login)
	add("POST", "logout", c.logout)
	add("GET", "users", c.listUsers)
	add("POST", "users", c.editUser)
	add("PATCH", "users/{id}", c.editUser)
	add("POST", "users/{id}/reset", c.editUser)
	add("POST", "users/{id}/reveal", c.revealLink)
	add("DELETE", "users/{id}", c.editUser)
	add("GET", "settings", c.settings)
	add("PUT", "settings", c.settings)
	add("GET", "settings/login", c.loginSettings)
	add("PUT", "settings/login", c.loginSettings)
	add("POST", "clear", c.clear)
	add("GET", "settings/runtime-logs", c.runtimeSettings)
	add("PUT", "settings/runtime-logs", c.runtimeSettings)
	add("GET", "runtime-logs", c.runtimeLogs)
	add("POST", "runtime-logs/clear", c.clearRuntime)
	add("GET", "audit", c.getAudit)
	add("GET", "summary", c.usage)
	add("GET", "logs", c.usage)
	add("POST", locationPath, c.lookupLocations)
	add("GET", locationSettingsPath, c.locationSettings)
	add("PUT", locationSettingsPath, c.locationSettings)
	add("POST", locationTestPath, c.testLocation)
	add("POST", locationSettingsPath+"/clear", c.clearLocationCache)
	add("GET", "security/client-ips", c.usage)
	add("GET", "security/non-doh-ips", c.usage)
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
	if c.router == nil {
		http.NotFound(w, r)
		return
	}
	c.router.ServeHTTP(w, r)
}

type lanOriginKey struct{}

// WrapLAN protects both the static site and API. Only the socket peer and
// bound IP are authoritative, including for requests from a local process.
func WrapLAN(bound netip.AddrPort, next http.Handler) http.Handler {
	ip := bound.Addr().Unmap()
	explicit := netip.AddrPortFrom(ip, bound.Port()).String()
	host := strings.TrimSuffix(explicit, ":80")
	origin := "http://" + host
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		src := peer.Addr().Unmap()
		if err != nil || (!src.IsPrivate() && !src.IsLoopback()) ||
			(r.Host != host && r.Host != explicit) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		ctx := context.WithValue(r.Context(), lanOriginKey{}, origin)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Explicit proxy listeners have already checked the peer and scheme for the
// whole site. The original local-only listener keeps its loopback behavior.
func requestOrigin(r *http.Request) string {
	if origin, ok := r.Context().Value(lanOriginKey{}).(string); ok {
		return origin
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	localProxy := err == nil && peer.Addr().Unmap().IsLoopback()
	if reverseproxy.VerifiedHTTPS(r) || r.TLS != nil || (localProxy && r.Header.Get("X-Forwarded-Proto") == "https") {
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
		limit := int64(8192)
		if r.Pattern == "PUT "+apiPath+locationSettingsPath || r.Pattern == "POST "+apiPath+locationTestPath {
			limit = 64 << 10
		}
		body, err := io.ReadAll(http.MaxBytesReader(r.w, r.Body, limit))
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
		// Location batches use POST to keep IPs out of URLs. They still
		// require Origin, session and CSRF checks, but never change admin
		// state. Do not serialize admin operations behind remote I/O.
		if r.Pattern != "POST "+apiPath+locationPath && r.Pattern != "POST "+apiPath+locationTestPath {
			c.write.Lock()
			defer c.write.Unlock()
		}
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
	return map[string]any{"locationSource": c.locations.source.Load().name(), "csrf": r.session.csrf, "publicURL": c.publicURL, "listeners": c.listeners, "servers": c.servers}, nil
}

// One global budget for the single administrator. Forwarding headers cannot
// multiply the allowed number of attempts or the memory used to verify hashes.
func (c *Console) checkLogin(r *request, username, password string) error {
	s := &c.sessions
	if time.Since(s.window) >= time.Minute {
		s.window = time.Now()
		s.attempts = 0
	}
	if s.attempts >= 5 {
		r.w.Header().Set("Retry-After", "60")
		return &apiError{429, "尝试次数过多，请一分钟后重试"}
	}
	if c.admin.matches(username, password) {
		s.attempts = 0
		return nil
	}
	s.attempts++
	c.audit("登录失败", "管理员账号或密码错误")
	return &apiError{401, "账号或密码不正确"}
}

func (c *Console) login(r *request) (any, error) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := r.decode(&body); err != nil {
		return nil, err
	}
	if err := c.checkLogin(r, body.Username, body.Password); err != nil {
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
