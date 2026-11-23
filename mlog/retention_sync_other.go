//go:build !linux

package mlog

func syncLogDirectory(string) error { return nil }
