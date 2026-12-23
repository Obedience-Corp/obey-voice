//go:build !windows

// Package dirsync makes a rename or a new file in a directory durable.
package dirsync

import "os"

// Sync flushes an open directory to disk.
func Sync(dir *os.File) error { return dir.Sync() }
