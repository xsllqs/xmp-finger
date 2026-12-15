package backend

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

//go:embed control_environment.ps1
var controlEnvironmentScript []byte
var controlEnvironmentMu sync.Mutex
var controlEnvironmentProgressMu sync.Mutex
var controlEnvironmentProgress = map[*App]struct {
	Dir, Action string
	Started     time.Time
	Busy        bool
}{}

func (a *App) controlEnvironmentStateDir() (string, error) {
	identity, err := user.Current()
	if err != nil {
		return "", err
	}
	return filepath.Join(a.resolveAppPath("data/system/state"), identity.Uid), nil
}

func (a *App) controlEnvironmentProtectLaunch(input browserStartInput) (browserStartInput, error) {
	dir, err := a.controlEnvironmentStateDir()
	if err != nil {
		return input, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "webrtc-launch.json"))
	if os.IsNotExist(err) {
		return input, nil
	}
	if err != nil {
		return input, err
	}
	var marker struct{ Enabled bool }
	if err = json.Unmarshal(data, &marker); err != nil {
		return input, fmt.Errorf("WebRTC 保护配置损坏，请重新切换或恢复环境")
	}
	if !marker.Enabled {
		return input, nil
	}
	args := []string{}
	for _, arg := range input.ExtraLaunchArgs {
		flag := strings.SplitN(strings.ToLower(strings.TrimSpace(arg)), "=", 2)[0]
		if flag != "--force-webrtc-ip-handling-policy" && flag != "--webrtc-ip-handling-policy" && flag != "--disable-non-proxied-udp" {
			args = append(args, arg)
		}
	}
	input.ExtraLaunchArgs = append(args, "--force-webrtc-ip-handling-policy=disable_non_proxied_udp", "--disable-non-proxied-udp")
	return input, nil
}

type ControlEnvironmentResult struct {
	Ok      bool                   `json:"ok"`
	Changed []string               `json:"changed"`
	Notes   []string               `json:"notes"`
	Errors  []string               `json:"errors"`
	Data    map[string]interface{} `json:"data"`
}

var controlUSZones = map[string]bool{"Pacific Standard Time": true, "Eastern Standard Time": true, "Central Standard Time": true, "Mountain Standard Time": true, "US Mountain Standard Time": true, "Alaskan Standard Time": true, "Hawaiian Standard Time": true}

func controlPSQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func controlPSEncode(s string) string {
	units := utf16.Encode([]rune(s))
	b := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[i*2:], u)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func controlEnvironmentCommand(action, zone, script, result, state string, syncClock bool) (string, error) {
	if action != "Inspect" && action != "SwitchEnvironment" && action != "RestoreEnvironment" {
		return "", fmt.Errorf("不支持的环境操作")
	}
	if !controlUSZones[zone] {
		return "", fmt.Errorf("请选择支持的美国时区")
	}
	syncArg := "$false"
	if syncClock {
		syncArg = "$true"
	}
	call := "& " + controlPSQuote(script) + " -Action " + controlPSQuote(action) + " -Zone " + controlPSQuote(zone) + " -ResultFile " + controlPSQuote(result) + " -StateRoot " + controlPSQuote(state) + " -SyncClock " + syncArg
	if action == "Inspect" {
		return call, nil
	}
	// Carry the invoking SID through UAC so an administrator's alternative
	// credentials cannot accidentally change that administrator's user settings.
	// A watchdog runs with the same elevated token. It bounds helpers even if
	// the non-elevated caller exits or Windows CIM/service providers hang.
	watch := "$ErrorActionPreference='SilentlyContinue'; $parent=[Diagnostics.Process]::GetProcessById(__ANT_PID__); if(-not $parent.WaitForExit(120000)){ $failure=@{Ok=$false;Changed=@();Notes=@('Some settings may already be applied; recovery snapshots were retained.');Errors=@('Environment operation exceeded two minutes and was terminated.');Data=$null}; [IO.File]::WriteAllText(" + controlPSQuote(result) + ",($failure|ConvertTo-Json -Depth 10),(New-Object Text.UTF8Encoding($false))); if(-not $parent.HasExited){$parent.Kill()} }"
	inner := "$ErrorActionPreference='Stop'; $env:PSModulePath=$null; $watch=" + controlPSQuote(watch) + "; $watch=$watch.Replace('__ANT_PID__',[string]$PID); $watchEncoded=[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($watch)); Start-Process -FilePath ([IO.Path]::Combine($env:SystemRoot,'System32','WindowsPowerShell','v1.0','powershell.exe')) -ArgumentList @('-NoProfile','-NonInteractive','-EncodedCommand',$watchEncoded) -WindowStyle Hidden | Out-Null; " + call + " -ExpectedSid '__ANT_SID__'"
	return "$ErrorActionPreference='Stop'; $env:PSModulePath=$null; $sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value; $inner=" + controlPSQuote(inner) + "; $inner=$inner.Replace('__ANT_SID__',$sid); try { $principal=New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent()); if($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)){ & ([scriptblock]::Create($inner)) }else{ $encoded=[Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($inner)); $p=Start-Process -FilePath ([IO.Path]::Combine($env:SystemRoot,'System32','WindowsPowerShell','v1.0','powershell.exe')) -ArgumentList @('-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand',$encoded) -Verb RunAs -WindowStyle Hidden -Wait -PassThru; if($p.ExitCode -ne 0){throw ('Environment helper failed: '+$p.ExitCode)} } }catch{if(-not(Test-Path -LiteralPath " + controlPSQuote(result) + ")){$failure=@{Ok=$false;Changed=@();Notes=@();Errors=@($_.Exception.Message);Data=$null};[IO.File]::WriteAllText(" + controlPSQuote(result) + ",($failure|ConvertTo-Json -Depth 10),(New-Object Text.UTF8Encoding($false)))};exit 1}", nil
}

func (a *App) ControlWindowsEnvironmentProgress() map[string]interface{} {
	if _, ok := controlSessions.Load(a); !ok {
		return nil
	}
	controlEnvironmentProgressMu.Lock()
	entry, ok := controlEnvironmentProgress[a]
	controlEnvironmentProgressMu.Unlock()
	if !ok {
		return map[string]interface{}{"busy": false}
	}
	value := map[string]interface{}{"busy": entry.Busy, "action": entry.Action, "elapsedSeconds": int(time.Since(entry.Started).Seconds()), "logDirectory": entry.Dir}
	if data, err := os.ReadFile(filepath.Join(entry.Dir, "progress.json")); err == nil {
		var progress map[string]interface{}
		if json.Unmarshal(data, &progress) == nil {
			value["stage"] = progress["Stage"]
		}
	}
	return value
}

func (a *App) ControlWindowsEnvironment(action, zone string, syncClock bool) (*ControlEnvironmentResult, error) {
	if _, err := a.ControlStatus(); err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		return nil, fmt.Errorf("此功能仅支持 Windows")
	}
	if !controlEnvironmentMu.TryLock() {
		return nil, fmt.Errorf("正在执行环境操作，请稍候")
	}
	defer controlEnvironmentMu.Unlock()
	// A separate request directory prevents stale results from being accepted.
	operations := a.resolveAppPath("data/system/operations")
	if err := os.MkdirAll(operations, 0700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(operations, "ant-environment-")
	if err != nil {
		return nil, err
	}
	controlEnvironmentProgressMu.Lock()
	controlEnvironmentProgress[a] = struct {
		Dir, Action string
		Started     time.Time
		Busy        bool
	}{dir, action, time.Now(), true}
	controlEnvironmentProgressMu.Unlock()
	defer func() {
		controlEnvironmentProgressMu.Lock()
		entry := controlEnvironmentProgress[a]
		entry.Busy = false
		controlEnvironmentProgress[a] = entry
		controlEnvironmentProgressMu.Unlock()
	}()
	script := filepath.Join(dir, "environment.ps1")
	result := filepath.Join(dir, "result.json")
	if err = os.WriteFile(script, []byte("\ufeff"+strings.TrimPrefix(string(controlEnvironmentScript), "\ufeff")), 0600); err != nil {
		return nil, err
	}
	command, err := controlEnvironmentCommand(action, zone, script, result, a.resolveAppPath("data/system"), syncClock)
	if err != nil {
		return nil, err
	}
	timeout := 140 * time.Second
	if action == "Inspect" {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", controlPSEncode(command))
	hideWindow(cmd)
	for _, entry := range os.Environ() {
		if !strings.EqualFold(strings.SplitN(entry, "=", 2)[0], "PSModulePath") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	// Use files instead of CombinedOutput pipes: RunAs descendants can inherit
	// pipes and keep cmd.Wait blocked after CommandContext has killed its parent.
	log, err := os.OpenFile(filepath.Join(dir, "operation.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, err
	}
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	_ = log.Close()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("环境操作超时；请查看当前状态和保留的恢复快照。日志目录：%s", dir)
	}
	raw, err := os.ReadFile(result)
	if err != nil {
		output, _ := os.ReadFile(filepath.Join(dir, "operation.log"))
		if len(output) > 4096 {
			output = output[len(output)-4096:]
		}
		return nil, fmt.Errorf("无法读取环境操作结果（进程：%v），日志目录：%s：%s", runErr, dir, strings.TrimSpace(string(output)))
	}
	var response ControlEnvironmentResult
	if err = json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "\ufeff")), &response); err != nil {
		return nil, err
	}
	return &response, nil
}
