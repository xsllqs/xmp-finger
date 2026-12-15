//go:build windows

package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestControlPortableWaiterStartup(t *testing.T) {
	for _, scenario := range []string{"slow", "exit", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			folder := t.TempDir()
			logPath := filepath.Join(folder, "ready.log")
			diagnosticPath := filepath.Join(folder, "startup.log")
			body := "Start-Sleep -Seconds 5; [IO.File]::WriteAllText($args[0],'waiter started'); Start-Sleep -Seconds 30"
			timeout := 10 * time.Second
			if scenario == "exit" {
				body = "[Console]::Error.WriteLine('fixture startup failure');exit 7"
			}
			if scenario == "timeout" {
				body = "Start-Sleep -Seconds 30"
				timeout = 300 * time.Millisecond
			}
			script := filepath.Join(folder, "startup.ps1")
			if err := os.WriteFile(script, []byte("\ufeff"+body), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PSModulePath", filepath.Join(folder, "unavailable-modules"))
			command := controlPortablePowerShell(script, logPath)
			for _, entry := range command.Env {
				if strings.HasPrefix(strings.ToLower(entry), "psmodulepath=") {
					t.Fatal("inherited incompatible module path")
				}
			}
			log, err := os.Create(diagnosticPath)
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			command.Stdout = log
			command.Stderr = log
			if err = command.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if command.Process != nil {
					_ = command.Process.Kill()
				}
			})
			err = controlWaitPortableWaiter(logPath, diagnosticPath, command, timeout)
			if scenario == "slow" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), diagnosticPath) {
					t.Fatal("missing startup failure diagnostics", err)
				}
				if scenario == "exit" && !strings.Contains(err.Error(), "fixture startup failure") {
					t.Fatal("startup stderr lost", err)
				}
			}
		})
	}
}

func TestControlPortableInstallerPreservesDataAndRollsBack(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "install", true: "rollback"}[fail], func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "中文安装目录")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			archive, _ := controlTestArchive(t, "")
			stage, files, err := controlStagePortableUpdate(archive, filepath.Join(t.TempDir(), "中文暂存目录"), "2026.12.8.2")
			if err != nil {
				t.Fatal(err)
			}
			sort.SliceStable(files, func(i, j int) bool {
				return files[i].Path != "runtime-lock.json" && files[j].Path == "runtime-lock.json"
			})
			for _, file := range files {
				target := filepath.Join(root, filepath.FromSlash(file.Path))
				if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(target, []byte("old:"+file.Path), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err = os.WriteFile(filepath.Join(root, "config.yaml"), []byte("user config"), 0600); err != nil {
				t.Fatal(err)
			}
			_ = os.Mkdir(filepath.Join(root, "data"), 0700)
			_ = os.WriteFile(filepath.Join(root, "data", "keep.db"), []byte("user data"), 0600)
			plan := controlInstallPlan{Root: root, Stage: stage, Backup: filepath.Join(root, "data", "backup"), Executable: "Ant-Browser-Local.exe", Pending: filepath.Join(root, "data", "pending.json"), Result: filepath.Join(root, "data", "result.json"), Files: files}
			encoded, _ := json.Marshal(plan)
			planPath := filepath.Join(stage, "plan.json")
			_ = os.WriteFile(planPath, encoded, 0600)
			script := controlPortableUpdateScript
			if fail {
				// Inject a one-shot copy failure into this isolated test script. Real script
				// rollback remains unchanged and must restore any files already replaced.
				injected := `function Copy-Retry([string]$Source,[string]$Destination){
    if($Source.StartsWith($plan.stage) -and $Destination.EndsWith('runtime-lock.json')){throw 'injected replacement failure'}
    Microsoft.PowerShell.Management\Copy-Item -LiteralPath $Source -Destination $Destination -Force -ErrorAction Stop
   }
`
				script = strings.Replace(script, "Write-Log 'waiter started: managed portable update'", injected+"Write-Log 'waiter started: managed portable update'", 1)
			}
			scriptPath := filepath.Join(stage, "test-install.ps1")
			_ = os.WriteFile(scriptPath, []byte("\ufeff"+script), 0600)
			command := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath, "-PlanPath", planPath, "-TargetPid", "0", "-NoRelaunch", "-NoProgress")
			output, runErr := command.CombinedOutput()
			if (runErr != nil) != fail {
				log, _ := os.ReadFile(filepath.Join(stage, "install-waiter.log"))
				result, _ := os.ReadFile(plan.Result)
				t.Fatalf("installer result: %v %s; log=%s; result=%s", runErr, output, log, result)
			}
			data, err := os.ReadFile(plan.Result)
			if err != nil {
				t.Fatalf("result missing: %v %s", err, output)
			}
			var result map[string]any
			if err = json.Unmarshal([]byte(strings.TrimPrefix(string(data), "\ufeff")), &result); err != nil {
				t.Fatal(err)
			}
			if result["ok"] != !fail {
				t.Fatal(result)
			}
			for _, file := range files {
				data, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(file.Path)))
				if err != nil {
					t.Fatal(err)
				}
				if fail {
					if string(data) != "old:"+file.Path {
						t.Fatalf("rollback failed for %s", file.Path)
					}
				} else if controlTestSum(data) != file.SHA256 {
					t.Fatalf("install hash mismatch: %s", file.Path)
				}
			}
			for name, want := range map[string]string{"config.yaml": "user config", "data/keep.db": "user data"} {
				data, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
				if err != nil || string(data) != want {
					t.Fatalf("user file modified: %s", name)
				}
			}
		})
	}
}

// Exercise the shipped PowerShell 5 script against the real next package:
// it cannot decode non-ASCII plan values until the new executable is installed.
func TestControlLegacyInstallerBootstrap(t *testing.T) {
	archive := os.Getenv("ANT_TEST_UPDATE_PACKAGE")
	if archive == "" {
		t.Skip("set ANT_TEST_UPDATE_PACKAGE")
	}
	stage, files, err := controlStagePortableUpdate(archive, t.TempDir(), os.Getenv("ANT_TEST_UPDATE_VERSION"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	plan := controlInstallPlan{Root: root, Stage: stage, Backup: filepath.Join(root, "backup"), Executable: "Ant-Browser-Local.exe", Pending: filepath.Join(root, "pending.json"), Result: filepath.Join(root, "result.json"), Files: files}
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range encoded {
		if b >= 128 {
			t.Fatal("legacy bootstrap plan contains non-ASCII path")
		}
	}
	planPath := filepath.Join(stage, "plan.json")
	if err = os.WriteFile(planPath, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(controlPortableUpdateScript, " -Raw -Encoding UTF8", " -Raw", 1)
	scriptPath := filepath.Join(stage, "legacy.ps1")
	if err = os.WriteFile(scriptPath, []byte("\ufeff"+legacy), 0600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", scriptPath, "-PlanPath", planPath, "-TargetPid", "0", "-NoRelaunch", "-NoProgress")
	if output, err := command.CombinedOutput(); err != nil {
		result, _ := os.ReadFile(plan.Result)
		t.Fatalf("legacy install failed: %v %s %s", err, output, result)
	}
	for _, file := range files {
		sum, err := sha256File(filepath.Join(root, filepath.FromSlash(file.Path)))
		if err != nil || sum != file.SHA256 {
			t.Fatalf("installed hash: %s %v", file.Path, err)
		}
	}
}

func TestControlUpdateTargetHelper(t *testing.T) {
	if os.Getenv("ANT_UPDATE_TARGET_FIXTURE") != "1" {
		return
	}
	for {
		time.Sleep(time.Second)
	}
}
func TestControlPortableInstallerForcesOnlyVerifiedClient(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		t.Run(map[bool]string{false: "verified", true: "mismatch"}[mismatch], func(t *testing.T) {
			root := t.TempDir()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(self)
			if err != nil {
				t.Fatal(err)
			}
			targetPath := filepath.Join(root, "fixture.exe")
			if err = os.WriteFile(targetPath, raw, 0700); err != nil {
				t.Fatal(err)
			}
			launch := func(path string) (*exec.Cmd, chan error) {
				cmd := exec.Command(path, "-test.run=^TestControlUpdateTargetHelper$")
				cmd.Env = append(os.Environ(), "ANT_UPDATE_TARGET_FIXTURE=1")
				hideWindow(cmd)
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- cmd.Wait() }()
				t.Cleanup(func() { _ = cmd.Process.Kill() })
				return cmd, done
			}
			target, targetDone := launch(targetPath)
			other, otherDone := launch(self)
			kernelPath := filepath.Join(root, "chrome", "bundled", "chrome.exe")
			if err = os.MkdirAll(filepath.Dir(kernelPath), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(kernelPath, raw, 0700); err != nil {
				t.Fatal(err)
			}
			kernel, kernelDone := launch(kernelPath)
			defer kernel.Process.Kill()

			archive, _ := controlTestArchive(t, "")
			stage, files, err := controlStagePortableUpdate(archive, t.TempDir(), "2026.12.8.2")
			if err != nil {
				t.Fatal(err)
			}
			executable := "fixture.exe"
			if mismatch {
				executable = "wrong.exe"
			}
			plan := controlInstallPlan{Root: root, Stage: stage, Backup: filepath.Join(root, "backup"), Executable: executable, Pending: filepath.Join(root, "pending.json"), Result: filepath.Join(root, "result.json"), Files: files}
			data, _ := json.Marshal(plan)
			planPath := filepath.Join(stage, "plan.json")
			_ = os.WriteFile(planPath, data, 0600)
			scriptPath := filepath.Join(stage, "installer.ps1")
			_ = os.WriteFile(scriptPath, []byte("\ufeff"+controlPortableUpdateScript), 0600)
			args := []string{"-PlanPath", planPath, "-TargetPid", fmt.Sprint(target.Process.Pid), "-NoRelaunch"}
			if mismatch {
				args = append(args, "-NoProgress")
			}
			cmd := controlPortablePowerShell(scriptPath, args...)
			output, err := cmd.CombinedOutput()
			if mismatch {
				if err == nil {
					t.Fatal("mismatched target accepted")
				}
				select {
				case <-targetDone:
					t.Fatal("unverified process terminated")
				default:
				}
			} else {
				if err != nil {
					t.Fatalf("install failed %v %s", err, output)
				}
				select {
				case <-targetDone:
				case <-time.After(time.Second):
					t.Fatal("client not forced to exit")
				}
				select {
				case <-kernelDone:
				case <-time.After(time.Second):
					t.Fatal("own kernel still holds executable lock")
				}
				result, err := os.ReadFile(plan.Result)
				if err != nil || !strings.Contains(string(result), "true") {
					t.Fatal("installation did not complete", string(result), err)
				}
			}
			select {
			case <-otherDone:
				t.Fatal("unrelated process terminated")
			default:
			}
			_ = other.Process.Kill()
			_ = target.Process.Kill()
		})
	}
}
