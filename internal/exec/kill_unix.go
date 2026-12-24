//go:build unix

package exec

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// startInGroup makes cmd the leader of a new process group, so that killGroup
// reaches the programs it starts and not only the shell.
func startInGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup stops cmd and every process in its group. A process that moved to
// another group or session is not reached.
func killGroup(cmd *exec.Cmd) error {
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
