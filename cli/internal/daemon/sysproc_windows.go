//go:build windows

package daemon

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// configureDetached isolates the Python daemon process from the Go CLI/TUI console on Windows
// so closing the Go TUI or pressing Ctrl+C never terminates long-running background jobs.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow,
	}
}
