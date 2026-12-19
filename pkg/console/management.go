package console

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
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

func (c *Console) listClients(*request) (any, error) {
	s := c.current.Load()
	list := make([]client, 0, len(s.Clients))
	for _, rec := range s.Clients {
		list = append(list, s.client(rec))
	}
	slices.SortFunc(list, func(a, b client) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return map[string][]client{"clients": list}, nil
}

func checkName(cfg config, id, name string) error {
	if name == "" || utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalid("客户端名称须为 1 到 64 个字符，不能包含控制字符")
	}
	for otherID, rec := range cfg.Clients {
		if id != otherID && strings.EqualFold(rec.Client.Name, name) {
			return &apiError{409, "已有同名客户端，请换一个名称"}
		}
	}
	return nil
}

func (c *Console) editClient(r *request) (any, error) {
	cfg := c.current.Load().clone()
	id := r.PathValue("id")
	rec, exists := cfg.Clients[id]
	if id != "" && !exists {
		return nil, &apiError{404, "该客户端已删除或不存在"}
	}
	var action, token string
	previous := rec.Client
	switch r.Method {
	case http.MethodDelete:
		delete(cfg.Clients, id)
		return nil, c.commit(cfg, "删除客户端", clientDetail(rec.Client, nil))
	case http.MethodPost:
		if id == "" {
			var input struct {
				Name string `json:"name"`
			}
			if err := r.decode(&input); err != nil {
				return nil, err
			}
			action = "添加客户端"
			id = rand.Text()
			rec.Client = client{ID: id, Name: strings.TrimSpace(input.Name), Enabled: true, CreatedAt: time.Now().Unix()}
			if err := checkName(cfg, id, rec.Client.Name); err != nil {
				return nil, err
			}
		} else {
			action = "重置客户端凭证"
			rec.Client.LastSeen = 0
		}
		token = randomToken()
		rec.Digest = sha256.Sum256([]byte(token))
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
			rec.Client.Name = strings.TrimSpace(*input.Name)
			if err := checkName(cfg, id, rec.Client.Name); err != nil {
				return nil, err
			}
			action = "重命名客户端"
		}
		if input.Enabled != nil {
			rec.Client.Enabled = *input.Enabled
			if input.Name != nil {
				action = "修改客户端名称和状态"
			} else if *input.Enabled {
				action = "启用客户端"
			} else {
				action = "停用客户端"
			}
		}
	}
	cfg.Clients[id] = rec
	var before *client
	if r.Method == http.MethodPatch {
		before = &previous
	}
	if err := c.commit(cfg, action, clientDetail(rec.Client, before)); err != nil {
		return nil, err
	}
	result := map[string]any{"client": c.current.Load().client(rec)}
	if token != "" {
		result["url"] = c.publicURL + "/" + token
	}
	return result, nil
}

func clientDetail(v client, before *client) string {
	label := func(c client) string {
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
	id, domain := params.Get("clientId"), params.Get("domain")
	if r.Pattern == "GET "+apiPath+"summary" {
		summary, err := c.stats.SummaryContext(r.Context(), from, to, id, domain)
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
	page, err := c.stats.LogsContext(r.Context(), from, to, id, domain, params.Get("type"), params.Get("rcode"), params.Get("cursor"), limit)
	if errors.Is(err, dnsstats.ErrInvalidCursor) {
		return nil, invalid("分页位置无效，请重新查询")
	}
	c.auditHealth(&page.Storage)
	return page, err
}
