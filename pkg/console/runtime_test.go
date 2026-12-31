package console

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/pmkol/mosdns-x/pkg/runtimehistory"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestRuntimeHistoryAPI(t *testing.T) {
	c, _ := setup(t)
	defer c.Close()
	dir := t.TempDir()
	s := runtimehistory.Open(dir)
	defer s.Close()
	c.SetRuntimeHistory(s)
	b := login(t, c, testPassword)
	b.send(t, "GET", "runtime-logs", "", 401, func(r *http.Request) { r.Header.Del("Cookie") })
	b.send(t, "POST", "runtime-logs/clear", `{"confirm":true}`, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	b.send(t, "PUT", "settings/runtime-logs", `{"path":"not-allowed"}`, 400)
	b.send(t, "GET", "runtime-logs?level=other", "", 400)
	b.send(t, "GET", "runtime-logs?cursor=xx", "", 400)
	l := s.Attach(zap.NewNop()).Named("proxy")
	l.Warn("upstream err", zap.String("query", "sensitive.example"))
	page := b.send(t, "GET", "runtime-logs?level=warn&component=proxy&q=stream", "", 200)
	require.Contains(t, page.Body.String(), "upstream err")
	require.NotContains(t, page.Body.String(), "sensitive.example")
	get := b.send(t, "GET", "settings/runtime-logs", "", 200)
	var st runtimehistory.Status
	require.NoError(t, json.Unmarshal(get.Body.Bytes(), &st))
	body := fmt.Sprintf(`{"enabled":false,"retentionDays":3,"maxSizeMiB":5,"version":%q`, st.Version)
	b.send(t, "PUT", "settings/runtime-logs", body+"}", 409)
	require.NoFileExists(t, filepath.Join(dir, "settings.yaml"))
	body += `,"confirm":true}`
	b.send(t, "PUT", "settings/runtime-logs", body, 200)
	b.send(t, "PUT", "settings/runtime-logs", body, 409)
	yaml, err := os.ReadFile(filepath.Join(dir, "settings.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(yaml), "enabled: false")
	b.send(t, "POST", "runtime-logs/clear", "{}", 400)
	b.send(t, "POST", "runtime-logs/clear", `{"confirm":true}`, 200)
	l.Warn("upstream err")
	require.Contains(t, b.send(t, "GET", "runtime-logs", "", 200).Body.String(), `"items":[]`)
	require.FileExists(t, filepath.Join(dir, "settings.yaml"))
}
