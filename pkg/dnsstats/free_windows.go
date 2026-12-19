package dnsstats

import "golang.org/x/sys/windows"

func freeBytes(dir string) int64 {
	path, err := windows.UTF16PtrFromString(dir)
	var available uint64
	if err != nil || windows.GetDiskFreeSpaceEx(path, &available, nil, nil) != nil {
		return -1
	}
	return int64(available)
}
