//go:build !windows

package backend

import "os/exec"

func controlStopGraphicsProbe(command *exec.Cmd) {
	if command.Process != nil {
		_ = command.Process.Kill()
	}
}
