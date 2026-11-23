//go:build !linux

package ecs_cache

func syncECSPersistenceDirectory(string) error { return nil }
