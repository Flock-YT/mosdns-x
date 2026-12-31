package mlog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRotateArchiveAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.log")
	for _, production := range []bool{false, true} {
		name := filepath.Join(dir, fmt.Sprintf("format-%v.log", production))
		log, closeLogger, err := NewLoggerWithClose(&LogConfig{File: name, Production: production, Rotate: true, StorgeTime: 3600})
		require.NoError(t, err)
		log.Info("format check")
		require.NoError(t, closeLogger())
		body, err := os.ReadFile(name)
		require.NoError(t, err)
		require.Contains(t, string(body), "format check")
		require.Equal(t, production, json.Valid(body))
	}
	old := time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
	require.NoError(t, os.WriteFile(path, []byte(old+" full message\n"), 0600))
	r, err := newRotator(path, time.Hour)
	require.NoError(t, err)
	defer r.Close()
	other := filepath.Join(r.dir, "not-ours.log")
	require.NoError(t, os.WriteFile(other, []byte("external"), 0600))
	r.mu.Lock()
	r.limit = 45
	r.mu.Unlock()
	for i := 0; i < 5; i++ {
		_, err = fmt.Fprintf(r, "%s line %d\n", time.Now().Format(time.RFC3339), i)
		require.NoError(t, err)
	}
	paths, err := filepath.Glob(filepath.Join(r.dir, "part-*.log"))
	require.NoError(t, err)
	require.Len(t, paths, 4)
	require.NoError(t, r.Close())
	r, err = newRotator(path, time.Hour)
	require.NoError(t, err)
	defer r.Close()
	r.mu.Lock()
	future := time.Now().Add(2 * time.Hour)
	r.now = func() time.Time { return future }
	r.mu.Unlock()
	require.NoError(t, r.maintain())
	paths, err = filepath.Glob(filepath.Join(r.dir, "part-*.log"))
	require.NoError(t, err)
	require.Empty(t, paths)
	require.FileExists(t, other)
	require.FileExists(t, path)
}

func TestRotatePreservesUnrecognizedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.log")
	require.NoError(t, os.WriteFile(path, []byte("unknown content"), 0600))
	r, err := newRotator(path, time.Hour)
	require.NoError(t, err)
	defer r.Close()
	old, err := filepath.Glob(filepath.Join(r.dir, "legacy-*.log"))
	require.NoError(t, err)
	require.Len(t, old, 1)
	raw, err := os.ReadFile(old[0])
	require.NoError(t, err)
	require.Equal(t, "unknown content", string(raw))
	_, _, err = NewLoggerWithClose(&LogConfig{Rotate: true, File: path})
	require.Error(t, err)
}

func TestRotateSeparatesIncompleteRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "interrupted.log")
	partial := time.Now().Format(time.RFC3339) + " incomplete"
	require.NoError(t, os.WriteFile(path, []byte(partial), 0600))
	r, err := newRotator(path, time.Hour)
	require.NoError(t, err)
	defer r.Close()
	_, err = fmt.Fprintln(r, time.Now().Format(time.RFC3339), "complete")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), partial)
	legacy, err := filepath.Glob(filepath.Join(r.dir, "legacy-*.log"))
	require.NoError(t, err)
	require.Len(t, legacy, 1)
	previous, err := os.ReadFile(legacy[0])
	require.NoError(t, err)
	require.Equal(t, partial, string(previous))
}

func TestRotateFollowsExternalReplacementAndTruncate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.log")
	r, err := newRotator(path, time.Hour)
	require.NoError(t, err)
	defer r.Close()
	now := time.Now().Format(time.RFC3339)
	_, err = fmt.Fprintln(r, now, "original")
	require.NoError(t, err)
	require.NoError(t, os.Truncate(path, 0))
	_, err = fmt.Fprintln(r, now, "after truncate")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "original")
	require.Contains(t, string(raw), "after truncate")
	if err = os.Rename(path, path+".old"); err != nil {
		t.Skip("platform disallows renaming an open file")
	}
	_, err = fmt.Fprintln(r, now, "new file")
	require.NoError(t, err)
	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(raw), "new file")
	backup, err := os.ReadFile(path + ".old")
	require.NoError(t, err)
	require.NotContains(t, string(backup), "new file")
}
