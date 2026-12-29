package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedConsole(t *testing.T) {
	h := Handler()
	get := func(target, encoding string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("Accept-Encoding", encoding)
		h.ServeHTTP(w, r)
		return w
	}
	index := get("/", "gzip;q=0")
	require.Equal(t, 200, index.Code)
	require.Equal(t, "no-store", index.Header().Get("Cache-Control"))
	require.NotEmpty(t, index.Header().Get("Content-Security-Policy"))
	require.Contains(t, index.Body.String(), `id="app"`)
	require.NotContains(t, index.Body.String(), "mosdns-x")
	require.NotContains(t, index.Body.String(), "/mark.svg")
	require.Contains(t, index.Body.String(), "<title>管理后台 · 登录</title>")
	require.Contains(t, index.Body.String(), `href="/grid.svg"`)
	assets := regexp.MustCompile(`(?:src|href)="(/[^"]+)"`).FindAllStringSubmatch(index.Body.String(), -1)
	require.NotEmpty(t, assets)
	for _, asset := range assets {
		w := get(asset[1], "")
		require.Equal(t, 200, w.Code, asset[1])
		require.NotEmpty(t, w.Header().Get("Content-Type"))
	}
	for _, p := range []string{"/../index.html", "/assets/", "/src/api.ts", "/index.html.gz", "/console.db", "/api/v1/session"} {
		require.Equal(t, 404, get(p, "").Code, p)
	}
	// Verify lazy chunks as well as the entry assets. Vite uses hashed names.
	require.NoError(t, fs.WalkDir(files, "static", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		require.True(t, strings.HasSuffix(name, ".gz"), name)
		p := strings.TrimSuffix(strings.TrimPrefix(name, "static"), ".gz")
		w := get(p, "br, gzip")
		require.Equal(t, "gzip", w.Header().Get("Content-Encoding"))
		if strings.HasPrefix(p, "/assets/") {
			require.Contains(t, w.Header().Get("Cache-Control"), "immutable")
		}
		z, err := gzip.NewReader(w.Body)
		require.NoError(t, err)
		content, err := io.ReadAll(z)
		require.NoError(t, err)
		require.NoError(t, z.Close())
		require.True(t, bytes.Equal(content, get(p, "identity").Body.Bytes()), p)
		return nil
	}))
}
