//go:build !windows

// Package winmem reads physical memory on Windows.
package winmem

// Physical reports nothing off Windows.
func Physical() (total, available uint64, ok bool) { return 0, 0, false }
