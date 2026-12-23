//go:build !windows

package onnxrt

import "golang.org/x/sys/unix"

// nativePath encodes a path as ORTCHAR_T, which is a byte string here.
func nativePath(path string) ([]byte, error) { return unix.ByteSliceFromString(path) }
