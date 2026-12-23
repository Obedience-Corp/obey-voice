package onnxrt

import "golang.org/x/sys/windows"

// nativePath encodes a path as ORTCHAR_T, which is UTF-16 on Windows.
func nativePath(path string) ([]uint16, error) { return windows.UTF16FromString(path) }
