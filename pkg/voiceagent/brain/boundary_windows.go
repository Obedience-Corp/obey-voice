package brain

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// homeVariables are the ways PowerShell and cmd name the home directory.
var homeVariables = []string{
	"${HOME}", "$HOME", "${env:USERPROFILE}", "$env:USERPROFILE", "%USERPROFILE%",
	"${env:HOME}", "$env:HOME", "%HOMEDRIVE%%HOMEPATH%",
}

// shellEscapes: a backslash separates folders here.
const shellEscapes = false

var sameVariable = strings.EqualFold

// onDrive completes a path that names no drive (\Users\x) or no root (C:x).
func onDrive(workDir, path string) string {
	switch {
	case path == "" || filepath.IsAbs(path):
		return path
	case os.IsPathSeparator(path[0]):
		return filepath.VolumeName(workDir) + path
	case len(path) > 2 && path[1] == ':' && len(filepath.VolumeName(path)) == 2:
		return path[2:]
	}
	return path
}

// expandAppData names the other per-user folders, which sit under home.
func expandAppData(path string) string {
	for _, name := range []string{"LOCALAPPDATA", "APPDATA"} {
		for _, form := range []string{"${env:" + name + "}", "$env:" + name, "%" + name + "%"} {
			if len(path) >= len(form) && strings.EqualFold(path[:len(form)], form) {
				return os.Getenv(name) + path[len(form):]
			}
		}
	}
	return path
}

// networkPath reports \\server\share and \\?\ paths, which can name a local
// folder in a form the boundary cannot compare.
func networkPath(path string) bool {
	return strings.HasPrefix(filepath.ToSlash(path), "//")
}

// isLink also covers junctions, which Go reports as irregular files.
func isLink(path string, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if info.Mode()&os.ModeIrregular == 0 {
		return false
	}
	_, err := os.Readlink(path)
	return err == nil
}

// longPath undoes 8.3 names such as PROGRA~1, so two spellings of a folder compare equal.
func longPath(path string) string {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(from, &buffer[0], uint32(len(buffer)))
	if err != nil || n == 0 || int(n) > len(buffer) {
		return path
	}
	return windows.UTF16ToString(buffer[:n])
}
