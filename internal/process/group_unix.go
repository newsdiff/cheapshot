//go:build unix

package process

import (
	"os/exec"
	"syscall"
)

// InOwnGroup keeps a Ctrl-C in the terminal, which goes to the whole group of cheapshot, away from the command. What
// the command started is killed with it.
func InOwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return cmd.Process.Kill()
	}
}
