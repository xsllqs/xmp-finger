//go:build darwin

package backend

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

func readControlSystemProxy(scheme string) (string, []string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return "", nil, fmt.Errorf("读取 macOS 系统代理失败")
	}
	return controlParseMacSystemProxy(string(output), scheme)
}
