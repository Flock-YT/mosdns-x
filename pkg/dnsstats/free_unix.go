//go:build linux || darwin || freebsd

package dnsstats

import "golang.org/x/sys/unix"

func freeBytes(dir string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) != nil {
		return -1
	}
	return max(0, int64(st.Bavail)*int64(st.Bsize))
}
