//go:build !linux && !darwin && !freebsd && !windows

package dnsstats

func freeBytes(string) int64 { return -1 }
