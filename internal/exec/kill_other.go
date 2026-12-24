//go:build !unix

package exec

import "os/exec"

func startInGroup(*exec.Cmd) {}

// killGroup stops only the shell: there are no process groups here. The
// programs it started can keep running.
func killGroup(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}
