//go:build unix

package reverseproxy

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPrivateSocket(t *testing.T) {
	// macOS limits socket addresses to 104 bytes. Use a short private path.
	dir, err := os.MkdirTemp("/tmp", "mx-")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "dns.sock")
	ctx := context.Background()
	for _, invalid := range []string{"@abstract", "relative", dir + "/./dns.sock"} {
		_, err = ListenUnix(ctx, invalid)
		require.Error(t, err)
	}
	for _, mode := range []os.FileMode{0770, 0755} {
		require.NoError(t, os.Chmod(dir, mode))
		_, err = ListenUnix(ctx, path)
		require.Error(t, err)
	}
	require.NoError(t, os.Chmod(dir, 0750))
	require.NoError(t, os.WriteFile(path, []byte("preserve"), 0600))
	_, err = ListenUnix(ctx, path)
	require.Error(t, err)
	require.FileExists(t, path)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Symlink("missing", path))
	_, err = ListenUnix(ctx, path)
	require.Error(t, err)
	require.NoError(t, os.Remove(path))

	l, err := ListenUnix(ctx, path)
	require.NoError(t, err)
	defer l.Close()
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0660), info.Mode().Perm())
	_, err = ListenUnix(ctx, path)
	require.Error(t, err)
	conn, err := net.Dial("unix", path)
	require.NoError(t, err)
	conn.Close()
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	require.NoError(t, l.Close())
	// Recover a stale listener after a process crash.
	restarted, err := ListenUnix(ctx, path)
	require.NoError(t, err)
	require.NoError(t, restarted.Close())
	require.NoFileExists(t, path)
}
