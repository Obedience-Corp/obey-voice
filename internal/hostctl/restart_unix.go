//go:build !windows

package hostctl

import (
	"fmt"
	"os"
	"syscall"
)

// Restart becomes program, with what this process was run with. It is the
// same process to whatever started it. It returns only if it cannot.
func Restart(program string) error {
	err := syscall.Exec(program, append([]string{program}, os.Args[1:]...), os.Environ())
	return fmt.Errorf("restart %s: %w", program, err)
}
