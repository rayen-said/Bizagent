//go:build !windows

package daemon

import (
	"os/exec"
	"syscall"
)

// configureDetached places the Python daemon in its own POSIX session (setsid)
// so closing the Go TUI terminal never delivers SIGHUP/SIGINT to active daemon jobs.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
