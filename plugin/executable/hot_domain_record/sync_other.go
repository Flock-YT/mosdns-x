//go:build !linux

package hot_domain_record

func syncPersistenceDirectory(string) error { return nil }
