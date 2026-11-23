//go:build !linux

package ipapi_tag

func syncPersistenceDirectory(string) error { return nil }
