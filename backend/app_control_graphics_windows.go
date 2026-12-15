//go:build windows

package backend

import (
	"os/exec"
	"strconv"
	"syscall"
)

func controlStopGraphicsProbe(command *exec.Cmd) {
	if command.Process == nil {
		return
	}
	stop := exec.Command("taskkill.exe", "/PID", strconv.Itoa(command.Process.Pid), "/T", "/F")
	stop.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = stop.Run()
	_ = command.Process.Kill()
}
