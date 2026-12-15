//go:build windows

package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (a *App) controlLaunchPortableUpdate(pending UpdatePendingInfo) error {
	downloaded := a.loadDownloadedUpdate()
	if downloaded == nil || downloaded.Version != pending.Version || len(downloaded.SHA256) != 64 {
		return fmt.Errorf("缺少更新包校验记录，请重新下载")
	}
	sum, err := sha256File(pending.InstallerPath)
	if err != nil || sum != downloaded.SHA256 {
		return fmt.Errorf("更新包校验失败，请重新下载")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	root := filepath.Dir(executable)
	stage, files, err := controlStagePortableUpdate(pending.InstallerPath, a.updateDataPath("updates"), pending.Version)
	if err != nil {
		return err
	}
	resultPath := a.updateDataPath("updates", "install-result.json")
	plan := controlInstallPlan{Root: root, Stage: stage, Backup: a.updateDataPath("updates", "backups", pending.Version+"-"+strconv.FormatInt(time.Now().UnixNano(), 10)), Executable: filepath.Base(executable), Pending: a.updateDataPath(updatePendingFile), Result: resultPath, Files: files}
	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	planPath := filepath.Join(stage, "install-plan.json")
	if err = os.WriteFile(planPath, data, 0600); err != nil {
		return err
	}
	scriptPath := filepath.Join(stage, "install-portable.ps1")
	if err = os.WriteFile(scriptPath, []byte("\ufeff"+controlPortableUpdateScript), 0600); err != nil {
		return err
	}
	logPath := filepath.Join(stage, "install-waiter.log")
	diagnosticPath := filepath.Join(stage, "install-startup.log")
	diagnostic, err := os.OpenFile(diagnosticPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer diagnostic.Close()
	command := controlPortablePowerShell(scriptPath, "-PlanPath", planPath, "-TargetPid", strconv.Itoa(os.Getpid()))
	command.Stdout = diagnostic
	command.Stderr = diagnostic
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
	if err = command.Start(); err != nil {
		return err
	}
	return controlWaitPortableWaiter(logPath, diagnosticPath, command, 30*time.Second)
}

func controlPortablePowerShell(script string, args ...string) *exec.Cmd {
	binary := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(binary); err != nil {
		binary = "powershell.exe"
	}
	command := exec.Command(binary, append([]string{"-NoProfile", "-NonInteractive", "-STA", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass", "-File", script}, args...)...)
	// A client launched from PowerShell 7 may inherit a module search path that
	// prevents Windows PowerShell 5 from loading its own built-in cmdlets.
	for _, entry := range os.Environ() {
		if !strings.EqualFold(strings.SplitN(entry, "=", 2)[0], "PSModulePath") {
			command.Env = append(command.Env, entry)
		}
	}
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
	return command
}

func controlWaitPortableWaiter(logPath, diagnosticPath string, command *exec.Cmd, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	failure := func(reason string) error {
		data, _ := os.ReadFile(diagnosticPath)
		if len(data) > 4096 {
			data = data[len(data)-4096:]
		}
		return fmt.Errorf("%s；客户端保持运行。启动日志：%s\n%s", reason, diagnosticPath, strings.TrimSpace(string(data)))
	}
	for {
		if data, err := os.ReadFile(logPath); err == nil && strings.Contains(string(data), "waiter started") {
			return nil
		}
		select {
		case err := <-done:
			return failure(fmt.Sprintf("安装等待脚本提前退出（%v）", err))
		case <-timer.C:
			if command.Process != nil {
				_ = command.Process.Kill()
			}
			<-done
			return failure("安装等待脚本在规定时间内未就绪，已取消本次安装")
		case <-tick.C:
		}
	}
}

func (a *App) ControlUpdateInstallResult() map[string]any {
	path := a.updateDataPath("updates", "install-result.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var result map[string]any
	if json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &result) != nil {
		return nil
	}
	return result
}
