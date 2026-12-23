//go:build !windows

package localsocket

import (
	"fmt"
	"os"
	"syscall"
)

// Private says whether dir is this user's alone. A socket carries key presses
// and pairing codes, and without a runtime directory it can sit under the
// shared temporary one, where anyone can make a directory of the expected name
// first.
func Private(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	case ok && int(stat.Uid) != os.Getuid():
		return fmt.Errorf("%s belongs to another user", dir)
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("%s is open to other users (mode %04o); it must be 0700", dir, info.Mode().Perm())
	}
	return nil
}
