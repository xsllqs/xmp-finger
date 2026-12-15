package backend

import (
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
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

func TestControlSessionRestoreMigration(t *testing.T) {
	a := controlTestApp(t)
	a.config.Browser.RestoreLastSession = false
	a.controlMigrateSessionRestore()
	if !a.config.Browser.RestoreLastSession {
		t.Fatal("default not enabled")
	}
	a.config.Browser.RestoreLastSession = false
	a.controlMigrateSessionRestore()
	if a.config.Browser.RestoreLastSession {
		t.Fatal("later user setting overwritten")
	}
}
func TestControlSessionRestoreTargets(t *testing.T) {
	for _, urls := range [][]string{nil, {"https://example.com"}} {
		launch, deferred, tabs := buildBrowserLaunchTargets(nil, urls, false, true, true)
		launch, deferred, tabs = controlDeferScreenTargets(launch, deferred, tabs, true)
		if len(launch) != 0 || len(deferred) != len(urls) || !tabs {
			t.Fatal("restore replaced by blank target", launch, deferred, tabs)
		}
	}
}
func TestControlSessionRestoreActualFury(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("actual Fury not enabled")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("<title>Session test</title><h1>" + r.URL.Path + "</h1>"))
	}))
	defer server.Close()
	a := controlTestApp(t)
	folder := t.TempDir()
	profile := &BrowserProfile{CoreId: controlFuryCoreID, ProfileName: "Restore test", FingerprintArgs: []string{"--fingerprint=1", "--window-size=1920,1080"}}
	for cycle := 0; cycle < 3; cycle++ {
		if err := controlShowBookmarkBar(folder); err != nil {
			t.Fatal(err)
		}
		port, _ := nextAvailablePort()
		launch, deferred, tabs := buildBrowserLaunchTargets(nil, nil, false, true, true)
		launch, _, _ = controlDeferScreenTargets(launch, deferred, tabs, true)
		args := buildBrowserLaunchArgs(folder, port, "direct://", nil, nil, nil, nil, launch, true)
		args = append(args, controlGraphicsFlags("software")...)
		if os.Getenv("ANT_TEST_VISIBLE") != "1" {
			args = append(args, "--headless=new")
		}
		cmd := exec.Command(filepath.Join(root, controlFuryPath, "chrome.exe"), args...)
		cleanup, err := controlPrepareFuryCommand(cmd, profile)
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			cleanup()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		stop := func() {
			_, _ = cdpBrowserCallResult(port, "Browser.close", map[string]any{})
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				controlStopGraphicsProbe(cmd)
				<-done
			}
			cleanup()
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				controlStopGraphicsProbe(cmd)
			}
		})
		ready := false
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			if _, e := cdpGetEndpointBody(port, "/json/version"); e == nil {
				ready = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !ready {
			stop()
			t.Fatal("browser not ready")
		}
		if err := a.controlStartScreen(profile, port); err != nil {
			stop()
			t.Fatal(err)
		}
		if cycle == 0 {
			for i := 1; i <= 2; i++ {
				if err := createBrowserStartTarget(port, server.URL+"/tab"+strconv.Itoa(i)); err != nil {
					stop()
					t.Fatal(err)
				}
			}
		}
		observed := []string{}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
			body, _ := cdpGetEndpointBody(port, "/json/list")
			var targets []struct{ Type, URL string }
			_ = json.Unmarshal(body, &targets)
			observed = nil
			for _, target := range targets {
				if target.Type == "page" && strings.HasPrefix(target.URL, server.URL) {
					observed = append(observed, target.URL)
				}
			}
			if len(observed) == 2 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if len(observed) != 2 {
			stop()
			t.Fatalf("cycle %d: missing restored tabs %v", cycle, observed)
		}
		for _, url := range observed {
            rendered:=false
            for deadline:=time.Now().Add(5*time.Second);time.Now().Before(deadline);{
                result := controlTestPageCall(t, port, url, "Runtime.evaluate", map[string]any{"expression": "document.readyState==='complete' && !!document.querySelector('h1')", "returnByValue": true})
                if value,ok:=result["result"].(map[string]any);ok&&value["value"]==true{rendered=true;break}
                time.Sleep(40*time.Millisecond)
            }
            if !rendered{stop();t.Fatal("restored tab did not render",url)}
		}
		time.Sleep(750 * time.Millisecond)
		stop()
		raw, err := os.ReadFile(filepath.Join(folder, "Default", "Preferences"))
		if err != nil {
			t.Fatal(err)
		}
		var prefs map[string]any
		if err = json.Unmarshal(raw, &prefs); err != nil {
			t.Fatal(err)
		}
		if prefs["bookmark_bar"].(map[string]any)["show_on_all_tabs"] != true {
			t.Fatal("bookmark bar not retained by actual Fury")
		}
		t.Logf("cycle %d: two tabs retained through SwiftShader and native session restore", cycle)
	}
}

func TestControlScreenReconcilesDisappearingTargets(t *testing.T) {
	for _, scenario := range []string{"stale-attach", "stale-session", "fatal", "no-live-page"} {
		t.Run(scenario, func(t *testing.T) {
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				enumerations := 0
				for {
					var call struct {
						ID     int64  `json:"id"`
						Method string `json:"method"`
					}
					if conn.ReadJSON(&call) != nil {
						return
					}
					response := map[string]any{"id": call.ID, "result": map[string]any{}}
					switch call.Method {
					case "Target.getTargets":
						enumerations++
						id := "replacement"
						if enumerations == 1 || scenario == "fatal" || scenario == "no-live-page" {
							id = "vanished"
						}
						response["result"] = map[string]any{"targetInfos": []any{map[string]any{"targetId": id, "type": "page"}}}
					case "Target.attachToTarget":
						message := "No target with given id found"
						if scenario == "fatal" {
							message = "Access denied"
						}
						delete(response, "result")
						response["error"] = map[string]any{"code": -32000, "message": message}
					}
					if conn.WriteJSON(response) != nil {
						return
					}
				}
			}))
			defer server.Close()
			conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			ready := make(chan error, 1)
			ready <- nil
			s := &controlScreen{conn: conn, calls: map[int64]chan controlScreenFrame{}, ready: map[string]chan error{"replacement": ready}, sessions: map[string]bool{}, done: make(chan struct{})}
			if scenario == "stale-session" {
				old := make(chan error, 1)
				old <- fmt.Errorf("Page.enable: Session with given id not found")
				s.ready["vanished"] = old
			}
			go s.read()
			defer s.close()
			err = s.initializePages(150 * time.Millisecond)
			if scenario == "fatal" {
				if err == nil || !strings.Contains(err.Error(), "Access denied") {
					t.Fatal("real protocol error hidden", err)
				}
			} else if scenario == "no-live-page" {
				if err == nil {
					t.Fatal("startup succeeded without live initialized page")
				}
			} else if err != nil {
				t.Fatal("transient target disappearance failed startup", err)
			}
		})
	}
}

func TestControlNativeCoresDoNotPauseEmbeddedPages(t *testing.T) {
	a := controlTestApp(t)
	for _, core := range []string{controlFuryCoreID, controlOfficialCoreID} {
		// No browser/debug endpoint exists. Native mode must not try to attach.
		profile := &BrowserProfile{ProfileId: core, CoreId: core}
		if err := a.controlStartScreen(profile, 0); err != nil {
			t.Fatal(core, err)
		}
		if _, exists := controlScreens.Load(controlScreenKey{a, profile.ProfileId}); exists {
			t.Fatal("native core registered legacy debugger controller", core)
		}
	}
}
