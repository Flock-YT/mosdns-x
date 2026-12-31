package runtimehistory

import (
	"os"

	"golang.org/x/sys/windows"
)

func lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

// Windows read-only attributes are represented by os.FileMode. ACLs are
// checked when creating the temporary file and preserving the original DACL.
func writable(string) bool { return true }

// Do not give an inherited ACL access to a previously restricted file.
func preserveOwner(f *os.File, path string, _ os.FileInfo) error {
	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := original.Owner()
	if err != nil {
		return err
	}
	temp, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	current, _, err := temp.Owner()
	if err != nil {
		return err
	}
	if !owner.Equals(current) {
		return os.ErrPermission
	}
	dacl, _, err := original.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(f.Name(), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
func syncDirectory(dir string) error { return nil }
