package console

import (
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pmkol/mosdns-x/pkg/dnsstats"
	bolt "go.etcd.io/bbolt"
)

func (c *Console) listUsers(*request) (any, error) {
	s := c.current.Load()
	list := make([]user, 0, len(s.Users))
	for _, rec := range s.Users {
		list = append(list, s.user(rec))
	}
	slices.SortFunc(list, func(a, b user) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return map[string][]user{"users": list}, nil
}

func checkName(cfg config, id, name string) error {
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalid("用户名须为 1 到 64 个字符，不能包含控制字符")
	}
	for otherID, rec := range cfg.Users {
		if id != otherID && strings.EqualFold(rec.User.Name, name) {
			return &apiError{409, "已有同名用户，请换一个名称"}
		}
	}
	return nil
}

func (c *Console) revealLink(r *request) (any, error) {
	if c.publicURL == "" {
		return nil, invalid("未启用 DoH，无法查看用户链接")
	}
	s := c.current.Load()
	rec, ok := s.Users[r.PathValue("id")]
	if !ok {
		return nil, &apiError{404, "该用户已删除或不存在"}
	}
	token, err := rec.openToken(c.tokenCipher)
	if err != nil {
		return nil, err
	}
	c.audit("查看用户链接", userDetail(rec.User, nil))
	return map[string]any{"user": s.user(rec), "url": c.publicURL + "/" + token}, nil
}

func (c *Console) editUser(r *request) (any, error) {
	if c.publicURL == "" {
		return nil, invalid("未启用 DoH，无法管理用户")
	}
	cfg := c.current.Load().clone()
	id := r.PathValue("id")
	rec, exists := cfg.Users[id]
	if id != "" && !exists {
		return nil, &apiError{404, "该用户已删除或不存在"}
	}
	var action, token string
	previous := rec.User
	switch r.Method {
	case http.MethodDelete:
		delete(cfg.Users, id)
		return nil, c.commit(cfg, "删除用户", userDetail(rec.User, nil))
	case http.MethodPost:
		if id == "" {
			var input struct {
				Name  string `json:"name"`
				Token string `json:"token"`
			}
			if err := r.decode(&input); err != nil {
				return nil, err
			}
			token = input.Token
			action = "添加用户"
			id = rand.Text()
			rec.User = user{ID: id, Name: strings.TrimSpace(input.Name), Enabled: true, CreatedAt: time.Now().Unix()}
			if err := checkName(cfg, id, rec.User.Name); err != nil {
				return nil, err
			}
		} else {
			var input struct {
				Token string `json:"token"`
			}
			if len(r.body) > 0 {
				if err := r.decode(&input); err != nil {
					return nil, err
				}
			}
			token = input.Token
			action = "更换用户 Token"
			rec.User.LastSeen = 0
		}
		if token == "" {
			token = randomToken()
		}
		if err := c.setToken(&rec, token); err != nil {
			return nil, err
		}
	case http.MethodPatch:
		var input struct {
			Name    *string `json:"name"`
			Enabled *bool   `json:"enabled"`
		}
		if err := r.decode(&input); err != nil {
			return nil, err
		}
		if input.Name == nil && input.Enabled == nil {
			return nil, invalid("请提供名称或启用状态")
		}
		if input.Name != nil {
			rec.User.Name = strings.TrimSpace(*input.Name)
			if err := checkName(cfg, id, rec.User.Name); err != nil {
				return nil, err
			}
			action = "重命名用户"
		}
		if input.Enabled != nil {
			rec.User.Enabled = *input.Enabled
			if input.Name != nil {
				action = "修改用户名和状态"
			} else if *input.Enabled {
				action = "启用用户"
			} else {
				action = "停用用户"
			}
		}
	}
	cfg.Users[id] = rec
	var before *user
	if r.Method == http.MethodPatch {
		before = &previous
	}
	if err := c.commit(cfg, action, userDetail(rec.User, before)); err != nil {
		return nil, err
	}
	result := map[string]any{"user": c.current.Load().user(rec)}
	if token != "" {
		result["url"] = c.publicURL + "/" + token
	}
	return result, nil
}

func userDetail(v user, before *user) string {
	label := func(c user) string {
		state := "停用"
		if c.Enabled {
			state = "启用"
		}
		return fmt.Sprintf("%q（%s）", c.Name, state)
	}
	detail := label(v)
	if before != nil {
		detail = label(*before) + " → " + detail
	}
	return detail + " · ID " + v.ID
}

func validSettings(s dnsstats.Settings) bool {
	return s.LogDays >= 1 && s.LogDays <= 365 && s.StatsDays >= 1 && s.StatsDays <= 3650
}

func (c *Console) loginSettings(r *request) (any, error) {
	prev := c.current.Load()
	if r.Method != http.MethodPut {
		return map[string]bool{"generic": prev.GenericLogin}, nil
	}
	var input struct {
		Generic *bool `json:"generic"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if input.Generic == nil {
		return nil, invalid("请指定是否开启登录页伪装")
	}
	if *input.Generic == prev.GenericLogin {
		return input, nil
	}
	cfg := prev.clone()
	cfg.GenericLogin = *input.Generic
	detail := "关闭"
	if cfg.GenericLogin {
		detail = "开启"
	}
	return input, c.commit(cfg, "修改登录页伪装", detail)
}

func (c *Console) settings(r *request) (any, error) {
	prev := c.current.Load()
	if r.Method != http.MethodPut {
		return prev.Settings, nil
	}
	var input struct {
		LogDays    int   `json:"logDays"`
		StatsDays  int   `json:"statsDays"`
		LogEnabled *bool `json:"logEnabled"`
		Confirm    bool  `json:"confirm"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if input.LogEnabled == nil {
		return nil, invalid("请指定是否记录查询明细")
	}
	opts := dnsstats.Settings{LogDays: input.LogDays, StatsDays: input.StatsDays, LogEnabled: *input.LogEnabled}
	if !validSettings(opts) {
		return nil, invalid("明细保留期限为 1 到 365 天，汇总为 1 到 3650 天")
	}
	if !input.Confirm && (opts.LogDays < prev.Settings.LogDays || opts.StatsDays < prev.Settings.StatsDays) {
		return nil, &apiError{409, "缩短保留期限会删除超期数据，请确认后再保存"}
	}
	cfg := prev.clone()
	cfg.Settings = opts
	detail := fmt.Sprintf("明细 %d 天，汇总 %d 天", opts.LogDays, opts.StatsDays)
	if !opts.LogEnabled {
		detail += "，暂停记录明细"
	}
	if err := c.commit(cfg, "修改保留策略", detail); err != nil {
		return nil, err
	}
	return opts, nil
}

func (c *Console) clear(r *request) (any, error) {
	var input struct {
		Target  string `json:"target"`
		Confirm bool   `json:"confirm"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	scope := map[string]string{"logs": "查询明细", "stats": "汇总统计", "all": "查询明细和汇总统计"}[input.Target]
	if scope == "" || !input.Confirm {
		return nil, invalid("请选择清理范围并确认操作")
	}
	if err := c.stats.Clear(input.Target); err != nil {
		c.audit("数据清理未完成", scope)
		return nil, err
	}
	c.audit("清理数据", scope)
	return nil, nil
}

func (c *Console) getAudit(*request) (any, error) {
	entries := make([]auditEntry, 0)
	if lost := c.lastAuditFailure.Load(); lost != 0 {
		entries = append(entries, auditEntry{lost, "审计记录不完整", "部分操作记录写入失败，请检查存储空间和文件权限"})
	}
	err := c.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(auditBucket)
		if b == nil {
			return errCorrupt
		}
		cursor := b.Cursor()
		for k, v := cursor.Last(); k != nil; k, v = cursor.Prev() {
			var e auditEntry
			if err := json.Unmarshal(v, &e); err != nil {
				return err
			}
			entries = append(entries, e)
		}
		return nil
	})
	return map[string][]auditEntry{"entries": entries}, err
}

func (c *Console) auditHealth(status *dnsstats.Storage) {
	if c.lastAuditFailure.Load() != 0 {
		status.LastError += " 本次启动后部分审计记录写入失败，请检查存储空间和文件权限。"
	}
}

func (c *Console) usage(r *request) (any, error) {
	params := r.URL.Query()
	first, errFrom := strconv.ParseInt(params.Get("from"), 10, 64)
	last, errTo := strconv.ParseInt(params.Get("to"), 10, 64)
	// Storage indexes use nanoseconds. Leave room for rounding the upper
	// bound to the next whole minute when querying aggregated data.
	if errFrom != nil || errTo != nil || first < 0 || last <= first || last > math.MaxInt64/int64(time.Second)-60 {
		return nil, invalid("请选择有效的起止时间")
	}
	from, to := time.Unix(first, 0), time.Unix(last, 0)
	id, domain := params.Get("userId"), params.Get("domain")
	publicIPs := r.Pattern == "GET "+apiPath+"security/client-ips"
	nonDoH := r.Pattern == "GET "+apiPath+"security/non-doh-ips"
	scope := dnsstats.Scope{UserID: id, Domain: domain}
	if !publicIPs && params.Has("serverId") {
		scope.ServerID = params.Get("serverId")
		if len(params["serverId"]) != 1 || scope.ServerID == "" || !slices.ContainsFunc(c.servers, func(s Server) bool { return s.ID == scope.ServerID }) {
			return nil, invalid("服务不存在，请重新选择服务")
		}
	}
	if publicIPs || nonDoH {
		page := 1
		if params.Has("page") {
			n, err := strconv.Atoi(params.Get("page"))
			if err != nil || n < 1 {
				return nil, invalid("请选择有效的页码")
			}
			page = n
		}
		if nonDoH {
			result, err := c.stats.NonDoHRemoteIPs(r.Context(), from, to, scope.ServerID, page)
			c.auditHealth(&result.Storage)
			return withLocationIPs(result), err
		}
		var ids []string
		if id == "" {
			for uid := range c.current.Load().Users {
				ids = append(ids, uid)
			}
		}
		result, err := c.stats.ClientIPsContext(r.Context(), from, to, id, page, ids)
		c.auditHealth(&result.Storage)
		return withLocationIPs(result), err
	}
	if r.Pattern == "GET "+apiPath+"summary" {
		var summary dnsstats.Summary
		var err error
		switch params.Get("view") {
		case "users":
			summary, err = c.stats.UserCounts(r.Context(), from, to, scope)
		case "storage":
			summary.Storage = c.stats.StorageStatus()
		default:
			summary, err = c.stats.SummaryFor(r.Context(), from, to, scope)
		}
		c.auditHealth(&summary.Storage)
		return summary, err
	}
	limit := 50
	if value := params.Get("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 200 {
			return nil, invalid("每页可查询 1 到 200 条明细")
		}
		limit = n
	}
	page, err := c.stats.LogsFor(r.Context(), from, to, scope, params.Get("type"), params.Get("rcode"), params.Get("cursor"), limit)
	if errors.Is(err, dnsstats.ErrInvalidCursor) {
		return nil, invalid("分页位置无效，请重新查询")
	}
	c.auditHealth(&page.Storage)
	return withLogIPs(page), err
}
