package console

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/pmkol/mosdns-x/pkg/runtimehistory"
)

// SetRuntimeHistory is called before serving requests. The server owns the
// store and closes it after the panel and plugins stop.
func (c *Console) SetRuntimeHistory(s *runtimehistory.Store) { c.history = s }

func runtimeError(err error) error {
	switch {
	case errors.Is(err, runtimehistory.ErrConflict), errors.Is(err, runtimehistory.ErrConfirm):
		return &apiError{http.StatusConflict, err.Error()}
	case errors.Is(err, runtimehistory.ErrConfig), errors.Is(err, runtimehistory.ErrUnavailable), errors.Is(err, runtimehistory.ErrWrite):
		return &apiError{http.StatusServiceUnavailable, err.Error()}
	case errors.Is(err, runtimehistory.ErrFilter), errors.Is(err, runtimehistory.ErrInvalid):
		return invalid(err.Error())
	}
	return err
}

func (c *Console) runtimeSettings(r *request) (any, error) {
	if r.Method == http.MethodGet {
		status, err := c.history.Status(r.Context())
		return status, runtimeError(err)
	}
	var input struct {
		Enabled       *bool  `json:"enabled"`
		RetentionDays int    `json:"retentionDays"`
		MaxSizeMiB    int    `json:"maxSizeMiB"`
		Version       string `json:"version"`
		Confirm       bool   `json:"confirm"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if input.Enabled == nil || input.Version == "" {
		return nil, invalid("请提供完整的运行日志设置和文件版本")
	}
	p := runtimehistory.Settings{Enabled: *input.Enabled, RetentionDays: input.RetentionDays, MaxSizeMiB: input.MaxSizeMiB}
	status, err := c.history.Save(r.Context(), p, input.Version, input.Confirm)
	if err == nil {
		c.audit("修改运行日志设置", "已写入 settings.yaml")
	}
	return status, runtimeError(err)
}

func (c *Console) clearRuntime(r *request) (any, error) {
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if err := r.decode(&input); err != nil {
		return nil, err
	}
	if !input.Confirm {
		return nil, invalid("请确认清空运行日志")
	}
	if err := c.history.Clear(r.Context()); err != nil {
		return nil, runtimeError(err)
	}
	c.audit("清空运行日志", "保留运行日志设置")
	return nil, nil
}

func (c *Console) runtimeLogs(r *request) (any, error) {
	q := r.URL.Query()
	f := runtimehistory.Filter{Level: strings.ToUpper(q.Get("level")), Component: strings.TrimSpace(q.Get("component")), Keyword: strings.TrimSpace(q.Get("q")), Cursor: q.Get("cursor")}
	for k, v := range map[string]*int64{"from": &f.From, "to": &f.To} {
		if q.Has(k) {
			n, err := strconv.ParseInt(q.Get(k), 10, 64)
			if err != nil || n < 0 || n > 253402300799 {
				return nil, invalid("无效的查询时间")
			}
			*v = n * 1000
		}
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > 200 {
			return nil, invalid("每页应为 1 到 200 条")
		}
		f.Limit = n
	}
	page, err := c.history.Query(r.Context(), f)
	return page, runtimeError(err)
}
