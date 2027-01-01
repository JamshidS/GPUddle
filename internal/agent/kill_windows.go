package agent

import (
	"os/exec"
	"strconv"
)

// killTree makes cancellation also stop the programs cmd started.
func killTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run() == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
