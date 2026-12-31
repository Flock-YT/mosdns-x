//go:build !windows

package runtimehistory

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func lock(f *os.File) error     { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
func writable(path string) bool { return unix.Access(path, unix.W_OK) == nil }
func preserveOwner(f *os.File, _ string, prev os.FileInfo) error {
	stat := prev.Sys().(*syscall.Stat_t)
	created, err := f.Stat()
	if err != nil {
		return err
	}
	owner := created.Sys().(*syscall.Stat_t)
	if owner.Uid == stat.Uid && owner.Gid == stat.Gid {
		return nil
	}
	return f.Chown(int(stat.Uid), int(stat.Gid))
}
func syncDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
