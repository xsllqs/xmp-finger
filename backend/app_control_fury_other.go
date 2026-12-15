//go:build !windows && !darwin

package backend

import (
	"fmt"
	"os/exec"
)

func controlAttachFuryConfig(command *exec.Cmd, config []byte) (func(), error) {
	return nil, fmt.Errorf("当前 Fury 集成仅支持 Windows")
}
