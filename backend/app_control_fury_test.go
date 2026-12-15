package backend

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestControlFuryConfig(t *testing.T) {
	for _, seed := range []string{"1", "2", "2147483647"} {
		args := controlFuryFingerprintArgs([]string{"--fingerprint=" + seed, "--window-size=1920,1080", "--lang=en-US", "--accept-lang=en-US,en", "--timezone=America/New_York"})
		data, err := controlFuryConfig(&BrowserProfile{ProfileName: "Test", FingerprintArgs: args})
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]any
		if err = json.Unmarshal(data, &config); err != nil {
			t.Fatal(err)
		}
		nav := config["navigator"].(map[string]any)
		if !strings.Contains(nav["userAgent"].(string), "Chrome/158.") {
			t.Fatal("wrong engine identity")
		}
		noise := config["noise"].(map[string]any)
		if noise["canvasSeed"].(float64) <= 0 || noise["audioSeed"].(float64) <= 0 {
			t.Fatal("native noise disabled")
		}
	}
	if controlFurySubSeed(1, "canvas") != 1473284732 || controlFurySubSeed(1, "audio") != 806554656 || controlFurySubSeed(1, "deviceId") != 71226143 {
		t.Fatal("seed derivation differs from Fury reference")
	}
}

func TestControlFuryDefaultPreservesOldProfiles(t *testing.T) {
	a := controlTestApp(t)
	for _, name := range []string{"bin/mihomo.exe", "bin/nowhere.exe", controlFuryPath + "/chrome.exe"} {
		path := a.resolveAppPath(name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	legacy := &BrowserProfile{ProfileId: "legacy", ProfileName: "Old", CoreId: "", FingerprintArgs: []string{"--fingerprint=606031630", "--window-size=1440,900"}}
	a.browserMgr.Profiles[legacy.ProfileId] = legacy
	if err := a.controlRegisterBundledCore(); err != nil {
		t.Fatal(err)
	}
	if legacy.CoreId != "default" || controlArg(legacy.FingerprintArgs, "--fingerprint") != "606031630" {
		t.Fatal("old profile was upgraded silently")
	}
	if err := a.controlRequireProfileCore(legacy.ProfileId); err == nil || !strings.Contains(err.Error(), "150") {
		t.Fatal("missing optional core not explained", err)
	}
	core, ok := a.browserMgr.GetDefaultCore()
	if !ok || core.CoreId != controlFuryCoreID {
		t.Fatal("Fury not default")
	}
	created, err := a.controlCreateFingerprint(BrowserProfileInput{ProfileName: "New"})
	if err != nil {
		t.Fatal(err)
	}
	if created.CoreId != controlFuryCoreID || controlArg(created.FingerprintArgs, "--fingerprint-brand-version") != controlFuryVersion {
		t.Fatal("new profile did not select Fury")
	}
	path := a.resolveAppPath("chrome/bundled/chrome.exe")
	if err := os.WriteFile(path, []byte("existing user core"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.controlRequireProfileCore(legacy.ProfileId); err != nil {
		t.Fatal("existing optional 150 core was rejected", err)
	}
}

func TestControlFuryActualGraphics(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("actual Fury core not enabled")
	}
	binary := filepath.Join(root, controlFuryPath, "chrome.exe")
	for _, seed := range []string{"1", "2"} {
		result := controlProbeGraphics(binary, "software", []string{"--fingerprint=" + seed, "--fingerprint-platform=windows"})
		if !result.Available || result.WebGLRenderer == "" || result.WebGLRenderer != result.WebGL2Renderer {
			t.Fatalf("Fury real draw failed: %+v", result)
		}
		want := "RTX 3060"
		if seed == "2" {
			want = "UHD Graphics"
		}
		if !strings.Contains(result.WebGLRenderer, want) {
			t.Fatalf("Fury persona not applied: %+v", result)
		}
		t.Logf("Fury %s: %+v", seed, result)
	}
}

func TestControlFurySecureSurfaceAndCanvas(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("actual Fury core not enabled")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><title>Ant Fury 158 test</title><body style='background:rgb(20,120,200);color:white;font:32px sans-serif'><h1>Ant Fury 158</h1><p>Native window rendering</p>"))
	}))
	defer server.Close()
	hashes := []string{}
	for _, seed := range []string{"1", "3", "2"} {
		folder := t.TempDir()
		binary := filepath.Join(root, controlFuryPath, "chrome.exe")
		profile := &BrowserProfile{ProfileName: "Fury surface test", CoreId: controlFuryCoreID, FingerprintArgs: []string{"--fingerprint=" + seed, "--window-size=1920,1080", "--lang=en-US", "--accept-lang=en-US,en", "--timezone=America/Los_Angeles"}}
		args := []string{"--user-data-dir=" + folder, "--remote-debugging-port=0", "--no-first-run", "--disable-background-networking", "--disable-component-update", "--lang=en-US", "--window-size=1920,1080", server.URL}
		if os.Getenv("ANT_TEST_VISIBLE") != "1" {
			args = append(args, "--headless=new")
		}
		args = append(args, controlGraphicsFlags("software")...)
		command := exec.Command(binary, args...)
		cleanup, err := controlPrepareFuryCommand(command, profile)
		if err != nil {
			t.Fatal(err)
		}
		if err = command.Start(); err != nil {
			cleanup()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- command.Wait() }()
		port := 0
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
			data, e := os.ReadFile(filepath.Join(folder, "DevToolsActivePort"))
			if e == nil {
				port, _ = strconv.Atoi(strings.Split(string(data), "\n")[0])
				if port > 0 {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if port == 0 {
			controlStopGraphicsProbe(command)
			<-done
			cleanup()
			t.Fatal("Fury endpoint missing")
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			ready, e := cdpCall(port, "Runtime.evaluate", map[string]any{"expression": "location.protocol==='http:' && document.readyState==='complete' && document.querySelector('h1')!==null", "returnByValue": true})
			if e == nil {
				if result, ok := ready["result"].(map[string]any); ok && result["value"] == true {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		expression := `(async()=>{for(let i=0;i<50&&!document.querySelector('h1');i++)await new Promise(r=>setTimeout(r,50));const c=document.createElement('canvas');c.width=300;c.height=150;const g=c.getContext('2d');g.fillStyle='#8ab';g.fillRect(0,0,300,150);g.font='21px Arial';g.fillStyle='#812';g.fillText('Ant Canvas 158 fingerprint',11,43);const values=[];for(let i=0;i<50;i++)values.push(c.toDataURL());const iframe=document.createElement('iframe');document.body.append(iframe);const worker=await new Promise(resolve=>{const w=new Worker(URL.createObjectURL(new Blob(['postMessage({ua:navigator.userAgent,cpu:navigator.hardwareConcurrency,memory:navigator.deviceMemory})'],{type:'text/javascript'})));w.onmessage=e=>{resolve(e.data);w.terminate()}});return JSON.stringify({secure:isSecureContext,ua:navigator.userAgent,cpu:navigator.hardwareConcurrency,memory:navigator.deviceMemory,high:await navigator.userAgentData.getHighEntropyValues(['fullVersionList','platformVersion','architecture','bitness']),screen:[screen.width,screen.height,screen.colorDepth,devicePixelRatio],frame:[iframe.contentWindow.screen.width,iframe.contentWindow.screen.height],ownScreen:Object.hasOwn(screen,'width'),zone:Intl.DateTimeFormat().resolvedOptions().timeZone,worker,stable:values.every(v=>v===values[0]),canvas:values[0]})})()`
		response, callErr := cdpCall(port, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true, "awaitPromise": true})
		if helper := os.Getenv("ANT_TEST_WINDOW_CAPTURE_HELPER"); helper != "" && os.Getenv("ANT_TEST_VISIBLE") == "1" {
			output, capErr := exec.Command("python", helper, strconv.Itoa(command.Process.Pid), filepath.Join(filepath.Dir(helper), "../runtime-cache/fury-window-"+seed+".png")).CombinedOutput()
			if capErr != nil {
				t.Errorf("native window capture failed: %v %s", capErr, output)
			}
		}
		_, _ = cdpBrowserCallResult(port, "Browser.close", map[string]any{})
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			controlStopGraphicsProbe(command)
			<-done
		}
		cleanup()
		if callErr != nil {
			t.Fatal(callErr)
		}
		text, _ := nestedString(response, "result", "value")
		var result map[string]any
		if err = json.Unmarshal([]byte(text), &result); err != nil {
			t.Fatalf("surface: %s %v", text, err)
		}
		if result["secure"] != true || result["stable"] != true || result["ownScreen"] != false || result["zone"] != "America/Los_Angeles" {
			t.Fatal(result)
		}
		if !strings.Contains(result["ua"].(string), "Chrome/158.") || result["memory"].(float64) != 32 {
			t.Fatal("engine or memory mismatch", result)
		}
		wantPlatform := "19.0.0"
		if seed == "2" {
			wantPlatform = "10.0.0"
		}
		if result["high"].(map[string]any)["platformVersion"] != wantPlatform {
			t.Fatal("native platform version mismatch", result)
		}
		worker := result["worker"].(map[string]any)
		if worker["ua"] != result["ua"] || worker["cpu"] != result["cpu"] || worker["memory"] != result["memory"] {
			t.Fatal("worker differs from page", result)
		}
		if !strings.Contains(text, controlFuryVersion) {
			t.Fatal("UA-CH full version mismatch", result)
		}
		screen := result["screen"].([]any)
		frame := result["frame"].([]any)
		if screen[0] != float64(1920) || screen[1] != float64(1080) || screen[3] != float64(1) || frame[0] != screen[0] || frame[1] != screen[1] {
			t.Fatal("native frame screen mismatch", result)
		}
		hashes = append(hashes, result["canvas"].(string))
		t.Logf("Fury seed=%s secure CPU=%v memory=%v screen=%v worker/native frame consistent; 50 stable Canvas reads", seed, result["cpu"], result["memory"], screen)
	}
	if hashes[0] == hashes[1] {
		t.Fatal("different seeds on same GPU did not change Canvas")
	}
}
