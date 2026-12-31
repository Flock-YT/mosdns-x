package console

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// Validate every resolved address immediately before dialing the numeric IP.
// No environment proxy, second DNS resolution or redirects can change the peer.
func dialLocation(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !locationIP(ip.String()).IsValid() || ip.Unmap() == netip.MustParseAddr("168.63.129.16") {
			return nil, invalid("服务地址必须解析到公网 IP")
		}
	}
	var dialer net.Dialer
	for _, ip := range ips {
		conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return conn, nil
		}
		err = e
	}
	if err == nil {
		err = invalid("服务地址没有可用的公网 IP")
	}
	return nil, err
}

func (s locationSettings) validate() error {
	if !s.Custom {
		return nil
	}
	if s.CacheDays < 0 || s.CacheDays > 3650 {
		return invalid("缓存期限须为 0 到 3650 天")
	}
	if s.Method != "GET" && s.Method != "POST" {
		return invalid("请选择 GET 或 POST")
	}
	if len(s.URL) > 2048 || len(s.Body) > 8192 || len(s.Prepare) > 8192 || len(s.Parse) > 8192 {
		return invalid("接口地址不能超过 2048 字节，正文与每段脚本不能超过 8192 字节")
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.ContainsAny(u.Host, "{}%") {
		return invalid("请使用不带账号、密码或片段的固定 HTTPS 地址")
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if _, err := netip.ParseAddr(name); err == nil {
		if !locationIP(name).IsValid() || name == "168.63.129.16" {
			return invalid("服务地址必须是公网地址")
		}
	} else if !strings.Contains(name, ".") || strings.HasSuffix(name, ".local") || strings.HasSuffix(name, ".localhost") {
		return invalid("请填写公网服务的完整域名")
	}
	if s.Method == "GET" && s.Body != "" {
		return invalid("GET 请求不支持正文")
	}
	if s.Prepare == "" && !strings.Contains(s.URL+s.Body, "{ip}") {
		found := false
		for _, value := range s.Headers {
			found = found || strings.Contains(value, "{ip}")
		}
		if !found {
			return invalid("请用 {ip} 标记查询地址，或提供请求脚本")
		}
	}
	if s.Parse == "" && s.Fields == (locationFields{}) {
		return invalid("请填写字段路径或响应脚本")
	}
	for _, path := range []string{s.Fields.Country, s.Fields.Region, s.Fields.City, s.Fields.AS, s.Fields.Label} {
		if len(path) > 256 {
			return invalid("字段路径过长")
		}
	}
	for key, values := range u.Query() {
		for _, v := range values {
			if sensitiveParam(key) && !strings.Contains(v, "{key}") {
				return invalid("请用 {key} 代替地址中的密钥")
			}
		}
	}
	return setLocationHeaders(make(http.Header), s.Headers, "", "")
}

func sensitiveParam(k string) bool {
	switch strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "-", ""), "_", "")) {
	case "key", "apikey", "token", "accesstoken", "authorization", "xapikey", "xauthtoken", "secret":
		return true
	}
	return false
}

func setLocationHeaders(dst http.Header, headers map[string]string, ip, key string) error {
	if len(headers) > 24 {
		return invalid("请求头过多")
	}
	for name, value := range headers {
		if !httpguts.ValidHeaderFieldName(name) || len(value) > 4096 {
			return invalid("请求头名称或长度有误")
		}
		switch strings.ToLower(name) {
		case "host", "connection", "cookie", "content-length", "transfer-encoding", "upgrade", "te", "trailer", "proxy-authorization", "proxy-connection", "forwarded", "x-forwarded-for", "x-forwarded-host", "x-real-ip", "expect":
			return invalid("不允许设置连接、身份转发或代理请求头")
		}
		if sensitiveParam(name) && !strings.Contains(value, "{key}") {
			return invalid("请使用 {key} 引用单独保存的密钥")
		}
		v := strings.NewReplacer("{ip}", ip, "{key}", key).Replace(value)
		if len(v) > 4096 || !httpguts.ValidHeaderFieldValue(v) {
			return invalid("请求头内容无效")
		}
		dst.Set(name, v)
	}
	return nil
}

type requestParts struct {
	Params  map[string]string `json:"params"`
	Headers map[string]string `json:"headers"`
	Body    *string           `json:"body"`
}

func (s locationSettings) request(ctx context.Context, ip, key string) (*http.Request, error) {
	var parts requestParts
	if s.Prepare != "" {
		if err := runLocationScript(ctx, s.Prepare, map[string]string{"ip": ip}, &parts); err != nil {
			return nil, err
		}
	}
	urlText := strings.NewReplacer("{ip}", url.QueryEscape(ip), "{key}", url.QueryEscape(key)).Replace(s.URL)
	body := s.Body
	if parts.Body != nil {
		body = *parts.Body
	}
	if s.Method == "GET" && body != "" {
		return nil, invalid("GET 请求不支持正文")
	}
	expand := strings.NewReplacer("{ip}", ip, "{key}", key)
	body = expand.Replace(body)
	if len(body) > 16<<10 {
		return nil, invalid("请求正文过长")
	}
	req, err := http.NewRequestWithContext(ctx, s.Method, urlText, strings.NewReader(body))
	if err != nil {
		return nil, invalid("无法生成请求，请检查地址模板")
	}
	if len(parts.Params) > 0 {
		query := req.URL.Query()
		for k, v := range parts.Params {
			if sensitiveParam(k) && !strings.Contains(v, "{key}") {
				return nil, invalid("请使用 {key} 引用单独保存的密钥")
			}
			query.Set(k, expand.Replace(v))
		}
		req.URL.RawQuery = query.Encode()
	}
	if len(req.URL.String()) > 8192 {
		return nil, invalid("请求地址过长")
	}
	if err := setLocationHeaders(req.Header, s.Headers, ip, key); err != nil {
		return nil, err
	}
	if err := setLocationHeaders(req.Header, parts.Headers, ip, key); err != nil {
		return nil, err
	}
	if req.Header.Get("Content-Type") == "" && body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func locationField(value any, path string) string {
	if path == "" {
		return ""
	}
	for _, key := range strings.Split(path, ".") {
		switch v := value.(type) {
		case map[string]any:
			value = v[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(v) {
				return ""
			}
			value = v[i]
		default:
			return ""
		}
	}
	switch value.(type) {
	case string, float64, json.Number:
		return fmt.Sprint(value)
	}
	return ""
}

func (s locationSettings) parse(ctx context.Context, ip string, body []byte) (string, error) {
	var data any
	err := json.Unmarshal(body, &data)
	var fields locationFields
	if s.Parse != "" {
		in := map[string]any{"ip": ip, "text": string(body), "data": data}
		if err := runLocationScript(ctx, s.Parse, in, &fields); err != nil {
			return "", err
		}
	} else {
		if err != nil {
			return "", invalid("服务没有返回有效的 JSON，文本响应请使用脚本解析")
		}
		f := s.Fields
		fields = locationFields{
			Country: locationField(data, f.Country), Region: locationField(data, f.Region),
			City: locationField(data, f.City), AS: locationField(data, f.AS), Label: locationField(data, f.Label),
		}
	}
	if label := strings.TrimSpace(fields.Label); label != "" && label != "-" {
		return label, nil
	}
	return (locationResponse{Country: fields.Country, Region: fields.Region, City: fields.City, AS: fields.AS}).label(), nil
}

func (c *Console) fetchCustom(ctx context.Context, s *locationSource, ip netip.Addr) (string, error) {
	key, err := c.openLocationSecret(s)
	if err != nil {
		return "", err
	}
	req, err := s.settings.request(ctx, ip.String(), key)
	if err != nil {
		return "", err
	}
	resp, err := c.locations.client.Do(req)
	if err != nil {
		return "", invalid("连接失败，请检查公网 HTTPS 地址、证书或超时设置")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", invalid(fmt.Sprintf("归属地服务返回 HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (16<<10)+1))
	if err != nil || len(body) > 16<<10 {
		return "", invalid("响应读取失败或超过 16 KiB")
	}
	// A provider reflecting its request must not expose a stored secret to
	// response scripts, the preview, or the persistent cache.
	leaks := func(v string) bool {
		return key != "" && (strings.Contains(v, key) || strings.Contains(v, url.QueryEscape(key)))
	}
	if leaks(string(body)) {
		return "", invalid("响应包含敏感字段，已丢弃")
	}
	label, err := s.settings.parse(ctx, ip.String(), body)
	if err != nil {
		return "", err
	}
	if len(label) > 512 || leaks(label) || strings.ContainsAny(label, "\x00\r\n") {
		return "", invalid("归属地结果含敏感字段、换行或超过 512 字节")
	}
	return label, nil
}
