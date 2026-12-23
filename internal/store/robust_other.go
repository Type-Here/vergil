//go:build !windows

package store

func isTransient(error) bool { return false }
