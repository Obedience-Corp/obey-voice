// Package dirsync makes a rename or a new file in a directory durable.
package dirsync

import "os"

// Sync does nothing: Windows refuses to flush a directory handle, and NTFS
// journals directory changes itself.
func Sync(*os.File) error { return nil }
