//go:build !windows

package brain

import "os"

var homeVariables = []string{"${HOME}", "$HOME"}

// shellEscapes: a backslash takes the next character as it is.
const shellEscapes = true

func sameVariable(a, b string) bool { return a == b }

func onDrive(_, path string) string { return path }

func expandAppData(path string) string { return path }

func networkPath(string) bool { return false }

func isLink(_ string, info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func longPath(path string) string { return path }
