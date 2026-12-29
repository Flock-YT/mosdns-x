//go:build unix

package reverseproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ListenUnix binds a private filesystem socket. The directory must be
// provisioned by the operator, not writable by the proxy, and inaccessible
// to unrelated users. The proxy can connect as a member of the socket group.
func ListenUnix(ctx context.Context, path string) (net.Listener, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("reverse proxy socket requires an absolute, clean filesystem path")
	}
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if !dir.IsDir() || dir.Mode().Perm()&0027 != 0 {
		return nil, errors.New("reverse proxy socket requires a private directory (0700 or 0750)")
	}

	// A privileged service must not delegate trust to the owner of a
	// caller-controlled directory, even if its permission bits look private.
	if stat, ok := dir.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != os.Geteuid() {
		return nil, errors.New("reverse proxy socket directory must be owned by the service user")
	}

	// An unclean shutdown can leave a socket behind. Never unlink a live
	// listener, a different file type, or a path that changed during the probe.
	before, err := os.Lstat(path)
	switch {
	case err == nil:
		if before.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("not a socket: %s", path)
		}
		d := net.Dialer{Timeout: time.Second}
		conn, dialErr := d.DialContext(ctx, "unix", path)
		if dialErr == nil {
			conn.Close()
			return nil, fmt.Errorf("socket already in use: %s", path)
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) {
			return nil, dialErr
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(before, after) {
			return nil, fmt.Errorf("socket changed during startup: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0660); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
