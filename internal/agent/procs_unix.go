//go:build !windows

package agent

import (
	"os/exec"
	"syscall"
)

// startGrouped starts cmd in a process group of its own. kill ends every process still in it, so that
// nothing the agent left running can change files after they were inspected. An interactive command
// stays in the terminal's group, because a background group may not read from the terminal.
func startGrouped(cmd *exec.Cmd, interactive bool) (kill func(), err error) {
	if interactive {
		return func() {}, cmd.Start()
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }, nil
}
