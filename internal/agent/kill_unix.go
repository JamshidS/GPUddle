//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
)

// killTree makes cancellation also stop the programs cmd started.
func killTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
