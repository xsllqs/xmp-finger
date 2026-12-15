package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const controlOfficialCoreID = "chrome-official"
const controlOfficialPath = "chrome/official"

func (a *App) controlOfficialAvailable() bool {
	info, err := os.Stat(a.resolveAppPath(controlOfficialPath + "/chrome.exe"))
	return err == nil && !info.IsDir()
}
func controlOfficialBinary(path string) bool {
	return strings.EqualFold(filepath.Base(filepath.Dir(path)), "official") && strings.EqualFold(filepath.Base(path), "chrome.exe")
}
func controlOfficialArgs(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key := strings.ToLower(strings.SplitN(strings.TrimSpace(arg), "=", 2)[0])
		blocked := strings.HasPrefix(key, "--fingerprint") || strings.HasPrefix(key, "--fury-") || key == "--disable-spoofing" || key == "--timezone" || key == "--user-agent" || key == "--user-agent-metadata" || key == "--force-device-scale-factor"
		if blocked {
			if !strings.Contains(arg, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
			}
			continue
		}
		out = append(out, arg)
	}
	return out
}
func controlOfficialProfileArgs(args []string) []string {
	args = controlOfficialArgs(args)
	if controlArg(args, "--window-size") == "" {
		args = append(args, "--window-size=1366,768")
	}
	return args
}
func controlOfficialSwitchError() error {
	return fmt.Errorf("官方 Chrome 使用独立数据目录，请新建实例选择官方内核，避免跨版本打开现有 Fury 数据")
}

func controlOfficialExpectedArgs(args []string) []string {
	out := []string{}
	for _, arg := range controlOfficialArgs(args) {
		if strings.SplitN(arg, "=", 2)[0] != "--window-size" {
			out = append(out, arg)
		}
	}
	return out
}
