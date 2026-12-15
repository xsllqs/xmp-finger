package backend

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestControlManualSocks5PersistenceAndIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/me") {
			w.Write([]byte(`{"username":"alice"}`))
		} else {
			w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()
	t.Setenv("ANT_CONTROL_URL", srv.URL)
	a := controlTestApp(t)
	input := LocalSocks5Input{Name: "My SOCKS5", Host: "::1", Port: 1080, Username: "user@name", Password: "p:a/s"}
	if err := a.ControlSaveLocalSocks5(input); err == nil {
		t.Fatal("unauthenticated edit allowed")
	}
	s := &controlSession{token: "test", done: make(chan struct{})}
	controlSessions.Store(a, s)
	if err := a.controlLoadLocalProxies(s, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := a.ControlSaveLocalSocks5(input); err != nil {
		t.Fatal(err)
	}
	snapshot := a.controlProxySnapshot()
	if len(snapshot) != 1 {
		t.Fatal("local entry missing")
	}
	id := snapshot[0].ProxyId
	u, _ := url.Parse(snapshot[0].ProxyConfig)
	password, _ := u.User.Password()
	if u.Host != "[::1]:1080" || u.User.Username() != input.Username || password != input.Password {
		t.Fatal("credentials/IPv6 did not round-trip")
	}
	if err := a.ControlSyncProxies(); err != nil {
		t.Fatal(err)
	}
	if len(a.controlProxySnapshot()) != 1 {
		t.Fatal("backend polling erased local proxy")
	}
	reloaded := &controlSession{}
	if err := a.controlLoadLocalProxies(reloaded, "alice"); err != nil || len(reloaded.locals) != 1 {
		t.Fatalf("local proxy not persisted: %v", err)
	}
	other := &controlSession{}
	if err := a.controlLoadLocalProxies(other, "bob"); err != nil || len(other.locals) != 0 {
		t.Fatal("another account inherited local credentials")
	}
	input.ID = "ant-control-1"
	if err := a.ControlSaveLocalSocks5(input); err == nil {
		t.Fatal("managed entry edit allowed")
	}
	if err := a.ControlDeleteLocalSocks5("ant-control-1"); err == nil {
		t.Fatal("managed entry delete allowed")
	}
	in, err := a.controlAuthorizeStart(browserStartInput{TemporaryProxyID: id, TemporaryProxyConfig: "http://evil"})
	if err != nil || in.TemporaryProxyConfig != snapshot[0].ProxyConfig {
		t.Fatalf("manual proxy not authorized from stored config: %v", err)
	}
	input.ID = id
	input.Port = 1081
	if err = a.ControlSaveLocalSocks5(input); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.controlProxySnapshot()[0].ProxyConfig, ":1081") {
		t.Fatal("edit not applied")
	}
	if err = a.ControlDeleteLocalSocks5(id); err != nil {
		t.Fatal(err)
	}
	if len(a.controlProxySnapshot()) != 0 {
		t.Fatal("delete not applied")
	}
	if _, err = a.controlAuthorizeStart(browserStartInput{TemporaryProxyID: id}); err == nil {
		t.Fatal("deleted proxy still authorized")
	}
	if _, err = os.Stat(s.localPath); err != nil {
		t.Fatal(err)
	}
}

func TestControlManualSocks5Validation(t *testing.T) {
	for _, input := range []LocalSocks5Input{
		{Name: "p", Host: "http://evil", Port: 80}, {Name: "p", Host: "127.0.0.1", Port: 0},
		{Name: "p", Host: "127.0.0.1", Port: 65536}, {Name: "p", Host: "127.0.0.1", Port: 1080, Username: "user"},
	} {
		if _, err := localSocks5Proxy(input); err == nil {
			t.Fatalf("accepted invalid input: %+v", input)
		}
	}
}

func TestControlExplicitDirectDelivery(t *testing.T) {
	old := controlLegacyFixtures
	controlLegacyFixtures = false
	defer func() { controlLegacyFixtures = old }()
	a := NewApp(t.TempDir())
	defer a.controlStopNowhereVectors()
	input := controlProxy{ID: 5, Name: "Direct assigned", DeliveryMode: "direct", Protocol: "socks5", Host: "::1", Port: 1080, Username: "user@name", Password: "p:a/s", Region: "US"}
	items, err := a.controlConvertProxies([]controlProxy{input})
	if err != nil || len(items) != 1 {
		t.Fatalf("direct delivery rejected: %v", err)
	}
	if items[0].ProxyId != "ant-control-5" || !strings.HasPrefix(items[0].GroupName, "直发 SOCKS5") || items[0].PreferredKernel != "native" {
		t.Fatal("incorrect direct proxy identity/stack")
	}
	u, _ := url.Parse(items[0].ProxyConfig)
	password, _ := u.User.Password()
	if u.Host != "[::1]:1080" || password != input.Password || u.User.Username() != input.Username {
		t.Fatal("incorrect IPv6/auth encoding")
	}
	pool, _ := controlVectorPools.Load(a)
	if len(pool.(*controlVectorPool).peers) != 0 {
		t.Fatal("direct delivery started a Vector")
	}
	for _, change := range []func(*controlProxy){func(p *controlProxy) { p.DeliveryMode = "" }, func(p *controlProxy) { p.Port = 0 }, func(p *controlProxy) { p.Protocol = "http" }, func(p *controlProxy) { p.Nowhere = &controlNowherePeer{} }, func(p *controlProxy) { p.Host = "http://evil" }} {
		invalid := input
		change(&invalid)
		if _, err := a.controlConvertProxies([]controlProxy{invalid}); err == nil {
			t.Fatal("invalid direct payload accepted")
		}
	}
}

func TestControlEnvironmentAllowlistAndEncoding(t *testing.T) {
	for _, action := range []string{"Inspect", "SwitchEnvironment", "RestoreEnvironment"} {
		for zone := range controlUSZones {
			command, err := controlEnvironmentCommand(action, zone, `C:\a'b\environment.ps1`, `C:\a'b\result.json`, `C:\state`, true)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(command, "a''") && !strings.Contains(command, "a''''") {
				t.Fatal("path not quoted")
			}
			if action == "Inspect" && strings.Contains(command, "-Verb RunAs") {
				t.Fatal("inspection requests elevation")
			}
			if action != "Inspect" && (!strings.Contains(command, "-Verb RunAs") || !strings.Contains(command, "ExpectedSid")) {
				t.Fatal("missing elevation/account guard")
			}
		}
	}
	for _, args := range [][2]string{{"SwitchEnvironment", "UTC';whoami"}, {"StopService", "Pacific Standard Time"}} {
		if _, err := controlEnvironmentCommand(args[0], args[1], "", "", "", false); err == nil {
			t.Fatal("unsupported input accepted")
		}
	}
	script := string(controlEnvironmentScript)
	if strings.Contains(script, "Set-Date") || !strings.Contains(script, "/resync /rediscover") || !strings.Contains(script, "Restore-Environment") {
		t.Fatal("clock synchronization or restoration missing")
	}
	// No privileged command is run by these tests.
}

func TestControlEnvironmentReadOnlyInspect(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows read-only inspection")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"username":"alice"}`)) }))
	defer srv.Close()
	t.Setenv("ANT_CONTROL_URL", srv.URL)
	a := controlTestApp(t)
	if _, err := a.ControlWindowsEnvironment("Inspect", "Pacific Standard Time", false); err == nil {
		t.Fatal("unauthenticated inspection allowed")
	}
	controlSessions.Store(a, &controlSession{token: "test", done: make(chan struct{})})
	result, err := a.ControlWindowsEnvironment("Inspect", "Pacific Standard Time", false)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ok || result.Data["TimeZone"] == nil || result.Data["LocalTime"] == nil {
		t.Fatalf("inspection failed: %+v", result)
	}
	if len(result.Changed) != 0 {
		t.Fatal("inspection reported system changes")
	}
}

func TestControlEnvironmentWebRTCLaunchProtection(t *testing.T) {
	a := NewApp(t.TempDir())
	dir, err := a.controlEnvironmentStateDir()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "webrtc-launch.json")
	input := browserStartInput{ExtraLaunchArgs: []string{"--force-webrtc-ip-handling-policy=default", "--webrtc-ip-handling-policy=default", "--disable-non-proxied-udp=false", "--lang=en-US"}}
	unprotected, err := a.controlEnvironmentProtectLaunch(input)
	if err != nil || len(unprotected.ExtraLaunchArgs) != 4 {
		t.Fatal("inactive protection modified launch arguments")
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(marker, []byte(`{"Enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	protected, err := a.controlEnvironmentProtectLaunch(input)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(protected.ExtraLaunchArgs, " ")
	if strings.Contains(args, "=default") || strings.Contains(args, "=false") || !strings.Contains(args, "--force-webrtc-ip-handling-policy=disable_non_proxied_udp") || !strings.Contains(args, "--lang=en-US") {
		t.Fatalf("incorrect protected args: %s", args)
	}
	if err = os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	restored, err := a.controlEnvironmentProtectLaunch(input)
	if err != nil || len(restored.ExtraLaunchArgs) != 4 {
		t.Fatal("restore did not remove added launch protection")
	}
	if err = os.WriteFile(marker, []byte(`broken`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = a.controlEnvironmentProtectLaunch(input); err == nil {
		t.Fatal("corrupt protection state was ignored")
	}
}

func TestControlEnvironmentPowerShellSyntax(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell parser")
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	for _, action := range []string{"Inspect", "SwitchEnvironment", "RestoreEnvironment"} {
		source, err := controlEnvironmentCommand(action, "Pacific Standard Time", `C:\a'b\environment.ps1`, `C:\a'b\result.json`, `C:\a'b\state`, true)
		if err != nil {
			t.Fatal(err)
		}
		// Parse the UAC wrapper as text. Never execute its privileged commands.
		parser := "$s=[Text.Encoding]::Unicode.GetString([Convert]::FromBase64String('" + controlPSEncode(source) + "'));$t=$null;$e=$null;[System.Management.Automation.Language.Parser]::ParseInput($s,[ref]$t,[ref]$e)|Out-Null;if($e.Count){$e|Out-String|Write-Output;exit 1}"
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-EncodedCommand", controlPSEncode(parser))
		hideWindow(cmd)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("invalid %s wrapper: %v %s", action, err, output)
		}
	}
}
