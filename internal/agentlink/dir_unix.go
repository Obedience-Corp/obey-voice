//go:build !windows

package agentlink

import (
	"fmt"
	"os"
	"syscall"
)

// private says whether dir is this user's alone. The socket carries key
// presses and the conversation, and without a runtime directory it sits
// under the shared temporary one, where anyone can make a directory of the
// expected name first.
func private(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir():
		return fmt.Errorf("agentlink: %s is not a directory", dir)
	case ok && int(stat.Uid) != os.Getuid():
		return fmt.Errorf("agentlink: %s belongs to another user", dir)
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf("agentlink: %s is open to other users (mode %04o); it must be 0700", dir, info.Mode().Perm())
	}
	return nil
}
