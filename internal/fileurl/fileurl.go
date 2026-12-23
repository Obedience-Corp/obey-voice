// Package fileurl converts between local paths and file URLs.
package fileurl

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// FromPath returns the file URL of an absolute path.
func FromPath(path string) url.URL {
	return fromSlash(filepath.ToSlash(path))
}

func fromSlash(path string) url.URL {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // C:/dir is /C:/dir in a URL
	}
	return url.URL{Scheme: "file", Path: path}
}

// Path returns the local path a parsed file URL names.
func Path(u *url.URL) string {
	return filepath.FromSlash(toSlash(u.Path, runtime.GOOS))
}

func toSlash(path, goos string) string {
	if goos == "windows" && len(path) > 2 && path[0] == '/' && path[2] == ':' {
		return path[1:]
	}
	return path
}
