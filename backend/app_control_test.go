package backend

import (
	"ant-chrome/backend/internal/browser"
	"ant-chrome/backend/internal/config"
	"ant-chrome/backend/internal/proxy"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func controlTestApp(t *testing.T) *App {
	t.Helper()
	previousLegacy := controlLegacyFixtures
	controlLegacyFixtures = os.Getenv("ANT_TEST_NOWHERE") != "1"
	t.Cleanup(func() { controlLegacyFixtures = previousLegacy })
	a := NewApp(t.TempDir())
	a.config = config.DefaultConfig()
	a.browserMgr = browser.NewManager(a.config, a.appRoot)
	if os.Getenv("ANT_TEST_NOWHERE") == "1" {
		data, err := os.ReadFile(filepath.Join(os.Getenv("ANT_BUNDLED_ROOT"), "bin/nowhere.exe"))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(a.resolveAppPath("bin"), 0755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(a.resolveAppPath("bin/nowhere.exe"), data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if s, ok := controlSessions.Load(a); ok {
			_ = a.controlInvalidate(s.(*controlSession))
		}
	})
	return a
}

func TestControlClientRejectsUnmarkedDirectUpstream(t *testing.T) {
	previous := controlLegacyFixtures
	controlLegacyFixtures = false
	defer func() { controlLegacyFixtures = previous }()
	a := NewApp(t.TempDir())
	defer a.controlStopNowhereVectors()
	if _, err := a.controlConvertProxies([]controlProxy{{ID: 1, Protocol: "socks5", Host: "127.0.0.1", Port: 1080}}); err == nil {
		t.Fatal("production client accepted a direct upstream without an explicit delivery mode")
	}
}

func TestControlLoginAndLaunchAuthorization(t *testing.T) {
	var revoked atomic.Bool
	var noGrants atomic.Bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/client/login" {
			var d map[string]string
			if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
				t.Error(err)
			}
			if d["username"] != "alice" || d["password"] != "test-password" || d["device_id"] == "" {
				t.Error("bad login payload")
			}
			_, _ = w.Write([]byte(`{"token":"control-test-token"}`))
			return
		}
		if revoked.Load() || r.Header.Get("Authorization") != "Bearer control-test-token" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":"session revoked"}`))
			return
		}
		switch r.URL.Path {
		case "/api/client/me":
			_, _ = w.Write([]byte(`{"username":"alice","role":"member"}`))
		case "/api/client/proxies":
			if noGrants.Load() {
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":42,"name":"Local test","protocol":"http","host":"127.0.0.1","port":18080}]}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer remote.Close()
	t.Setenv("ANT_CONTROL_URL", remote.URL)
	a := controlTestApp(t)
	a.browserMgr.Profiles["test-profile"] = &browser.Profile{ProfileId: "test-profile", ProxyId: "ant-control-42"}
	a.browserMgr.Profiles["fresh"] = &browser.Profile{ProfileId: "fresh", ProxyId: "__direct__"}
	input := browserStartInput{ProfileID: "test-profile"}
	if _, err := a.controlAuthorizeStart(input); err == nil {
		t.Fatal("unauthenticated launch allowed")
	}
	identity, err := a.ControlLogin("alice", "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if identity.Username != "alice" {
		t.Fatal("wrong identity")
	}
	if a.browserMgr.Profiles["fresh"].ProxyId != "ant-control-42" {
		t.Fatal("fresh profile not bound to assigned proxy")
	}
	if list, _ := a.BrowserProxyList(); len(list) != 1 || list[0].ProxyId != "ant-control-42" || list[0].PreferredKernel != "native" {
		t.Fatalf("unexpected assigned pool: %+v", list)
	}
	if err := a.SaveBrowserProxies([]BrowserProxy{{ProxyId: "local", ProxyName: "Local", ProxyConfig: "direct://"}}); err == nil {
		t.Fatal("client-side pool edits allowed")
	}
	result, err := a.controlAuthorizeStart(input)
	if err != nil {
		t.Fatal(err)
	}
	if result.TemporaryProxyID != "ant-control-42" || result.TemporaryProxyConfig != "http://127.0.0.1:18080" {
		t.Fatalf("not using authoritative proxy: %+v", result)
	}
	input.ForceDirectProxy = true
	if _, err = a.controlAuthorizeStart(input); err == nil {
		t.Fatal("direct launch allowed")
	}
	noGrants.Store(true)
	// Observe the real 15-second background monitor; do not call sync manually.
	for deadline := time.Now().Add(18 * time.Second); time.Now().Before(deadline); {
		if len(a.controlProxySnapshot()) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if list, _ := a.BrowserProxyList(); len(list) != 0 {
		t.Fatal("revoked proxy remained visible")
	}
	if len(a.config.Browser.Proxies) != 0 {
		t.Fatal("revoked proxy remained cached")
	}
	input.ForceDirectProxy = false
	if _, err = a.controlAuthorizeStart(input); err == nil {
		t.Fatal("empty grants silently allowed launch")
	}
	revoked.Store(true)
	if _, err = a.ControlStatus(); err == nil {
		t.Fatal("revoked account allowed")
	}
	if _, ok := controlSessions.Load(a); !ok {
		t.Fatal("workspace automatically logged out")
	}
}

func TestControlBundledRuntimeDefaults(t *testing.T) {
	a := controlTestApp(t)
	a.controlConfigureRuntimes()
	if a.config.Browser.DefaultConnectorType != "native" || a.config.Browser.ClashBinaryPath != "" {
		t.Fatal("native connection is not default")
	}
	found := false
	for _, core := range a.config.Browser.Cores {
		if core.CoreId == "default" && core.CorePath == "chrome/bundled" && core.IsDefault {
			found = true
		}
	}
	if !found {
		t.Fatal("bundled Chromium is not default")
	}
	for _, name := range []string{"bin/nowhere.exe", "chrome/bundled/chrome.exe"} {
		path := a.resolveAppPath(name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test-fixture-only"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.config.Browser.Proxies = []BrowserProxy{{ProxyId: "stale", ProxyName: "Old", ProxyConfig: "http://127.0.0.1:9"}}
	if err := a.controlRegisterBundledCore(); err != nil {
		t.Fatal(err)
	}
	if len(a.config.Browser.Proxies) != 0 {
		t.Fatal("startup retained a stale local pool")
	}
}

func TestControlBundledBrowserThroughMihomo(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("bundled runtime smoke test not enabled")
	}
	a := controlTestApp(t)
	if os.Getenv("ANT_TEST_FORCE_SOFTWARE") == "1" {
		original := controlGraphicsProbe
		t.Cleanup(func() { controlGraphicsProbe = original })
		controlGraphicsProbe = func(binary, mode string, args []string) controlGraphicsResult {
			if mode == "native" {
				return controlGraphicsResult{Mode: mode, Available: false, SoftwareAdapter: true, Error: "test simulates the reported Basic Render Driver failure"}
			}
			return original(binary, mode, args)
		}
	}
	a.config.Browser.DefaultConnectorType = "mihomo"
	a.config.Browser.ClashBinaryPath = filepath.Join(root, "bin/mihomo.exe")
	chromeCore := filepath.Join(root, "chrome/bundled")
	coreID := "default"
	if os.Getenv("ANT_TEST_FURY") == "1" {
		chromeCore = filepath.Join(root, controlFuryPath)
		coreID = controlFuryCoreID
	}
	if os.Getenv("ANT_TEST_OFFICIAL") == "1" {
		chromeCore = filepath.Join(root, controlOfficialPath)
		coreID = controlOfficialCoreID
	}
	if comparison := os.Getenv("ANT_TEST_CHROME_CORE"); comparison != "" {
		chromeCore = comparison
	}
	a.config.Browser.Cores = []BrowserCore{{CoreId: coreID, CoreName: "Bundled Chromium", CorePath: chromeCore, IsDefault: true}}
	a.config.Browser.DefaultLaunchArgs = []string{"--disable-background-networking", "--disable-component-update", "--no-first-run"}
	lightStart := false
	a.config.Browser.LightStartEnabled = &lightStart
	a.clashMgr = proxy.NewClashManager(a.config, a.appRoot)
	t.Cleanup(a.clashMgr.StopAll)
	if _, err := a.ControlLogin(os.Getenv("ANT_TEST_USER"), os.Getenv("ANT_TEST_PASSWORD")); err != nil {
		t.Fatal(err)
	}
	items := a.controlProxySnapshot()
	if len(items) != 1 {
		t.Fatalf("expected one backend-assigned fixture proxy, got %d", len(items))
	}
	if raw := os.Getenv("ANT_TEST_MANUAL_PROXY"); raw != "" {
		var input LocalSocks5Input
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		if err := a.ControlSaveLocalSocks5(input); err != nil {
			t.Fatal(err)
		}
		if err := a.ControlSyncProxies(); err != nil {
			t.Fatal(err)
		}
		pool := a.controlProxySnapshot()
		if len(pool) != 2 {
			t.Fatal("manual proxy did not coexist with managed resource")
		}
		items = []BrowserProxy{pool[1]}
	}
	fingerprintArgs, fingerprintErr := a.ControlGenerateFingerprint(nil)
	if fingerprintErr != nil {
		t.Fatal(fingerprintErr)
	}
	if coreID == controlFuryCoreID {
		fingerprintArgs = controlFuryFingerprintArgs(fingerprintArgs)
	}
	if coreID == controlOfficialCoreID {
		fingerprintArgs = controlOfficialProfileArgs(fingerprintArgs)
	}
	profile := &browser.Profile{ProfileId: "bundled-smoke", ProfileName: "Bundled smoke", UserDataDir: "data/bundled-smoke", CoreId: coreID, FingerprintArgs: fingerprintArgs, ProxyId: items[0].ProxyId, ProxyConfig: items[0].ProxyConfig, ProxyMode: "fixed", LaunchArgs: []string{"--headless=new"}}
	if os.Getenv("ANT_TEST_VISIBLE") == "1" {
		profile.LaunchArgs = nil
	}
	// Simulate only our per-user marker; never change host registry or adapters.
	protectionDir, protectionErr := a.controlEnvironmentStateDir()
	if protectionErr != nil {
		t.Fatal(protectionErr)
	}
	if err := os.MkdirAll(protectionDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(protectionDir, "webrtc-launch.json"), []byte(`{"Enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.browserMgr.Profiles[profile.ProfileId] = profile
	healthData, healthErr := proxy.FetchIPHealthInfo(items[0].ProxyId, a.getLatestProxies(), a.xrayMgr, a.singboxMgr, a.clashMgr, a.mieruMgr, "mihomo", &proxy.IPHealthConfig{URL: "http://ant-iphealth.invalid/info", Source: "fixture", Timeout: 10 * time.Second})
	if healthErr != nil || healthData["ip"] != "198.51.100.10" {
		t.Fatalf("IP health did not traverse the selected real proxy bridge: %v %v", healthData, healthErr)
	}
	started, err := a.BrowserInstanceStartWithParams(profile.ProfileId, nil, []string{"http://ant-runtime-test.invalid/probe"}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = a.BrowserInstanceStop(profile.ProfileId) })
	if !started.Running || started.Pid == 0 || started.DebugPort == 0 {
		t.Fatal("bundled Chromium did not become ready")
	}
	if !strings.Contains(strings.Join(started.LastLaunchArgs, " "), "--force-webrtc-ip-handling-policy=disable_non_proxied_udp") {
		t.Fatal("one-click WebRTC protection missing from actual Chromium launch")
	}
	if !strings.Contains(strings.Join(started.LastLaunchArgs, " "), "--proxy-server=http://127.0.0.1:") {
		t.Fatalf("Mihomo bridge not used: %v", started.LastLaunchArgs)
	}
	client := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		response, e := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", started.DebugPort))
		if e == nil {
			var tabs []struct {
				Title string `json:"title"`
			}
			_ = json.NewDecoder(response.Body).Decode(&tabs)
			response.Body.Close()
			for _, tab := range tabs {
				if tab.Title == "Ant bundled runtime test" {
					ready = true
				}
			}
		}
		if ready {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatal("Chromium did not load the test page through assigned proxy / Mihomo")
	}
	screenResult, screenErr := cdpCall(started.DebugPort, "Runtime.evaluate", map[string]any{"expression": "JSON.stringify(window.antFirstScreen || [screen.width,screen.height,innerWidth,innerHeight])", "returnByValue": true})
	if screenErr != nil {
		t.Fatal(screenErr)
	}
	screenValue, _ := nestedString(screenResult, "result", "value")
	var screen []int
	if err := json.Unmarshal([]byte(screenValue), &screen); err != nil {
		t.Fatal(err)
	}
	wantWidth, wantHeight := controlScreenSize(fingerprintArgs)
	if coreID == controlOfficialCoreID && len(screen) >= 2 {
		wantWidth, wantHeight = screen[0], screen[1]
	}
	diagnostic, diagnosticErr := cdpCall(started.DebugPort, "Runtime.evaluate", map[string]any{"expression": "JSON.stringify({outer:[outerWidth,outerHeight],gl:!!document.createElement('canvas').getContext('webgl')})", "returnByValue": true})
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		value, _ := nestedString(diagnostic, "result", "value")
		if !strings.Contains(value, "\"outer\":[0,0]") {
			break
		}
		time.Sleep(40 * time.Millisecond)
		diagnostic, diagnosticErr = cdpCall(started.DebugPort, "Runtime.evaluate", map[string]any{"expression": "JSON.stringify({outer:[outerWidth,outerHeight],gl:!!document.createElement('canvas').getContext('webgl')})", "returnByValue": true})
	}
	t.Logf("main-page geometry/GPU: %v %v", diagnostic, diagnosticErr)
	if diagnosticErr != nil {
		t.Fatal(diagnosticErr)
	}
	geometryValue, _ := nestedString(diagnostic, "result", "value")
	var geometry struct {
		Outer []int
		GL    bool
	}
	_ = json.Unmarshal([]byte(geometryValue), &geometry)
	if len(geometry.Outer) != 2 || geometry.Outer[0] <= 0 || geometry.Outer[1] <= 0 || !geometry.GL {
		t.Fatalf("invalid native geometry/GPU: %s", geometryValue)
	}
	if len(screen) < 2 || screen[0] != wantWidth || screen[1] != wantHeight {
		t.Fatalf("first page saw incorrect virtual screen: %v, want %dx%d", screen, wantWidth, wantHeight)
	}
	if len(screen) >= 7 && (screen[4] > screen[0] || screen[5] > screen[1] || screen[6] != 1) {
		t.Fatalf("inconsistent screen work area/density: %v", screen)
	}
	if err := createBrowserStartTarget(started.DebugPort, "http://ant-runtime-test.invalid/probe?second=1"); err != nil {
		t.Fatal(err)
	}
	var secondScreen []int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		data, _ := cdpGetEndpointBody(started.DebugPort, "/json/list")
		var targets []struct {
			URL string `json:"url"`
			WS  string `json:"webSocketDebuggerUrl"`
		}
		_ = json.Unmarshal(data, &targets)
		for _, target := range targets {
			if !strings.Contains(target.URL, "second=1") {
				continue
			}
			result := controlTestPageCall(t, started.DebugPort, "second=1", "Runtime.evaluate", map[string]any{"expression": "JSON.stringify(window.antFirstScreen)", "returnByValue": true})
			value, _ := nestedString(result, "result", "value")
			_ = json.Unmarshal([]byte(value), &secondScreen)
		}
		if len(secondScreen) >= 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(secondScreen) < 2 || secondScreen[0] != wantWidth || secondScreen[1] != wantHeight {
		t.Fatalf("new tab first-script screen mismatch: %v", secondScreen)
	}
	// Match Ctrl+T followed by typing a URL, rather than creating only tabs that
	// already have a destination at creation time.
	if err := createBrowserStartTarget(started.DebugPort, "chrome://newtab/"); err != nil {
		t.Fatal(err)
	}
	var newTabWS string
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		data, _ := cdpGetEndpointBody(started.DebugPort, "/json/list")
		var tabs []struct {
			URL string `json:"url"`
			WS  string `json:"webSocketDebuggerUrl"`
		}
		_ = json.Unmarshal(data, &tabs)
		for _, tab := range tabs {
			if strings.HasPrefix(tab.URL, "chrome://newtab") {
				newTabWS = tab.WS
			}
		}
		if newTabWS != "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if newTabWS == "" {
		t.Fatal("new tab missing")
	}
	controlTestPageCall(t, started.DebugPort, "chrome://newtab", "Page.navigate", map[string]any{"url": "http://ant-runtime-test.invalid/probe?typed=1"})
	typedReady := false
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		data, _ := cdpGetEndpointBody(started.DebugPort, "/json/list")
		var tabs []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		_ = json.Unmarshal(data, &tabs)
		for _, tab := range tabs {
			if strings.Contains(tab.URL, "typed=1") && tab.Title == "Ant bundled runtime test" {
				typedReady = true
			}
		}
		if typedReady {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !typedReady {
		t.Fatal("typing a URL into the new tab did not load the proxy fixture")
	}
	for index := 0; index < 3; index++ {
		needle := fmt.Sprintf("extra=%d", index)
		target, err := cdpBrowserCallResult(started.DebugPort, "Target.createTarget", map[string]any{"url": "http://ant-runtime-test.invalid/probe?" + needle})
		if err != nil {
			t.Fatal(err)
		}
		loaded := false
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
			data, _ := cdpGetEndpointBody(started.DebugPort, "/json/list")
			var tabs []struct{ URL, Title string }
			_ = json.Unmarshal(data, &tabs)
			for _, tab := range tabs {
				if strings.Contains(tab.URL, needle) && tab.Title == "Ant bundled runtime test" {
					loaded = true
				}
			}
			if loaded {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if !loaded {
			t.Fatal("additional tab did not request the proxy fixture: ", needle)
		}
		data := controlTestPageCall(t, started.DebugPort, needle, "Runtime.evaluate", map[string]any{"expression": "JSON.stringify(window.antFirstScreen)", "returnByValue": true})
		value, _ := nestedString(data, "result", "value")
		var sizes []int
		_ = json.Unmarshal([]byte(value), &sizes)
		if len(sizes) < 2 || sizes[0] != wantWidth || sizes[1] != wantHeight {
			t.Fatalf("additional tab read physical screen before emulation: %v", sizes)
		}
		if _, err = cdpBrowserCallResult(started.DebugPort, "Target.closeTarget", map[string]any{"targetId": target["targetId"]}); err != nil {
			t.Fatal(err)
		}
	}
	_, frameErr := cdpCall(started.DebugPort, "Runtime.evaluate", map[string]any{"expression": "window.__antFrameScreen=null;window.addEventListener('message',e=>{if(e.origin==='http://ant-runtime-frame.invalid')window.__antFrameScreen=e.data.antFrameScreen});var f=document.createElement('iframe');f.src='http://ant-runtime-frame.invalid/probe';document.body.appendChild(f);true", "returnByValue": true})
	if frameErr != nil {
		t.Fatal(frameErr)
	}
	var frameScreen []int
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		result, e := cdpCall(started.DebugPort, "Runtime.evaluate", map[string]any{"expression": "JSON.stringify(window.__antFrameScreen)", "returnByValue": true})
		if e == nil {
			value, _ := nestedString(result, "result", "value")
			_ = json.Unmarshal([]byte(value), &frameScreen)
		}
		if len(frameScreen) >= 2 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(frameScreen) < 2 || frameScreen[0] != wantWidth || frameScreen[1] != wantHeight {
		t.Fatalf("cross-origin frame first-script screen mismatch: %v", frameScreen)
	}
	runtimeInfo, runtimeErr := evaluateBrowserFingerprintRuntime(started.DebugPort)
	if runtimeErr != nil {
		t.Fatalf("fingerprint runtime audit: %v; stderr=%s", runtimeErr, a.browserProcessMonitors[profile.ProfileId].stderrTail.String())
	}
	t.Logf("Runtime audit: screen=%dx%d CPU=%d memory=%v lang=%s zone=%s platform=%s canvas=%s audio=%s", runtimeInfo.ScreenWidth, runtimeInfo.ScreenHeight, runtimeInfo.HardwareConcurrency, runtimeInfo.DeviceMemory, runtimeInfo.Language, runtimeInfo.Timezone, runtimeInfo.Platform, runtimeInfo.CanvasHash, runtimeInfo.AudioHash)
	controlTestOnlineDiagnostics(t, a, profile, started.DebugPort, wantWidth, wantHeight)
	// Same saved profile: repeated reads and a full browser restart retain the
	// identity, while the generator test separately rejects reused seeds.
	repeated, repeatErr := evaluateBrowserFingerprintRuntime(started.DebugPort)
	if repeatErr != nil || repeated.CanvasHash != runtimeInfo.CanvasHash {
		t.Fatalf("Canvas is not stable within the saved identity: %v; stderr=%s", repeatErr, a.browserProcessMonitors[profile.ProfileId].stderrTail.String())
	}
	if _, err := a.BrowserInstanceStop(profile.ProfileId); err != nil {
		t.Fatal(err)
	}
	restarted, restartErr := a.BrowserInstanceStartWithParams(profile.ProfileId, nil, []string{"http://ant-runtime-test.invalid/probe"}, true)
	if restartErr != nil {
		t.Fatal(restartErr)
	}
	var restartInfo BrowserFingerprintRuntimeInfo
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		info, e := evaluateBrowserFingerprintRuntime(restarted.DebugPort)
		if e != nil {
			t.Logf("restart evaluation: %v", e)
		}
		if e == nil && info.CanvasHash != "" {
			restartInfo = info
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if restartInfo.CanvasHash != runtimeInfo.CanvasHash || restartInfo.HardwareConcurrency != runtimeInfo.HardwareConcurrency || restartInfo.ScreenWidth != runtimeInfo.ScreenWidth {
		t.Fatalf("saved identity changed after restart: canvas %s -> %s; stderr=%s", runtimeInfo.CanvasHash, restartInfo.CanvasHash, a.browserProcessMonitors[profile.ProfileId].stderrTail.String())
	}
	t.Log("Verified actual Chromium page load through bundled Mihomo and selected proxy", items[0].ProxyId)
	if os.Getenv("ANT_TEST_NOWHERE") == "1" && strings.HasPrefix(a.controlProxySnapshot()[0].GroupName, "Nowhere / ") {
		local, parseErr := url.Parse(a.controlProxySnapshot()[0].ProxyConfig)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		a.controlReleaseLocalSession()
		connection, dialErr := net.DialTimeout("tcp", local.Host, 300*time.Millisecond)
		if dialErr == nil {
			connection.Close()
			t.Fatal("client shutdown left a Nowhere Vector listening")
		}
	}
}

func TestControlServerConfiguration(t *testing.T) {
	for _, url := range []string{"http://remote.example", "https://u:p@example.com", "https://example.com?token=x", "file:///test"} {
		t.Setenv("ANT_CONTROL_URL", url)
		if _, err := controlURL(); err == nil {
			t.Fatalf("invalid service accepted: %s", url)
		}
	}
	t.Setenv("ANT_CONTROL_URL", "")
	if url, err := controlURL(); err != nil || url != "https://xmp.mobml.com" {
		t.Fatalf("production default: %s %v", url, err)
	}
}

func TestControlInvalidationClosesOwnedInstances(t *testing.T) {
	a := controlTestApp(t)
	a.browserMgr.Profiles["running"] = &browser.Profile{ProfileId: "running", Running: true, DebugPort: 12345}
	oldClose := closeBrowserViaCDPForStop
	closeBrowserViaCDPForStop = func(int, time.Duration) bool { return true }
	t.Cleanup(func() { closeBrowserViaCDPForStop = oldClose })
	session := &controlSession{token: "test", done: make(chan struct{})}
	controlSessions.Store(a, session)
	if err := a.controlInvalidate(session); err != nil {
		t.Fatal(err)
	}
	if a.browserMgr.Profiles["running"].Running {
		t.Fatal("instance remained running after lock")
	}
	select {
	case <-session.done:
	default:
		t.Fatal("heartbeat not stopped")
	}
	if err := a.controlInvalidate(session); err != nil {
		t.Fatal("repeated invalidation must be safe")
	}
}

func TestControlLoginScreenCanClose(t *testing.T) {
	a := controlTestApp(t)
	if ShouldBlockClose(a, nil) {
		t.Fatal("login screen cannot close without the authenticated modal")
	}
}

// Opt-in test against the real Python control plane. Credentials are supplied
// by the temporary verification runner, never committed to source code.
func TestControlRealLocalService(t *testing.T) {
	user, password := os.Getenv("ANT_TEST_USER"), os.Getenv("ANT_TEST_PASSWORD")
	if user == "" || password == "" {
		t.Skip("local service credentials not supplied")
	}
	a := controlTestApp(t)
	if _, err := a.ControlLogin(user, password+"-wrong"); err == nil {
		t.Fatal("wrong password accepted")
	}
	identity, err := a.ControlLogin(user, password)
	if err != nil {
		t.Fatal(err)
	}
	if identity.Username != user {
		t.Fatal("wrong logged-in account")
	}
	if _, err = a.ControlStatus(); err != nil {
		t.Fatal(err)
	}
	if err = a.ControlLogout(); err != nil {
		t.Fatal(err)
	}
	if _, err = a.ControlStatus(); err == nil {
		t.Fatal("logout did not lock account")
	}
}

func TestControlConnectionFailurePolicy(t *testing.T) {
	for _, kind := range []string{"temporary", "server-error", "unauthorized", "forbidden", "expired"} {
		t.Run(kind, func(t *testing.T) {
			a := controlTestApp(t)
			session := &controlSession{token: "fixture", done: make(chan struct{})}
			controlSessions.Store(a, session)
			a.browserMgr.Profiles["keep-open"] = &BrowserProfile{ProfileId: "keep-open", Running: true}
			session.identity = &ControlIdentity{Username: "alice"}
			session.proxies = []BrowserProxy{{ProxyId: "cached-managed", ProxyConfig: "socks5://127.0.0.1:1234"}}
			var err error = fmt.Errorf("temporary network failure")
			switch kind {
			case "server-error":
				err = &controlHTTPError{503, "temporarily unavailable"}
			case "unauthorized":
				err = &controlHTTPError{401, "expired"}
			case "forbidden":
				err = &controlHTTPError{403, "disabled"}
			case "expired":
				session.offlineSince = time.Now().Add(-3 * time.Minute)
			}
			a.controlHandleConnectionError(session, err)
			if !a.browserMgr.Profiles["keep-open"].Running {
				t.Fatal("automatic failure closed browser")
			}
			if cached := a.ControlWorkspaceIdentity(); cached == nil || cached.Username != "alice" {
				t.Fatal("workspace identity lost")
			}
			if len(a.controlProxySnapshot()) != 1 {
				t.Fatal("cached resources disappeared")
			}
			retained := a.ControlHasSession()
			want := true
			if retained != want {
				t.Fatalf("session retained=%v want=%v", retained, want)
			}
		})
	}
}
