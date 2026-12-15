package backend

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func controlTestPageCall(t *testing.T, port int, needle, method string, params map[string]any) map[string]any {
	t.Helper()
	body, err := cdpGetEndpointBody(port, "/json/list")
	if err != nil {
		t.Fatal(err)
	}
	var tabs []struct {
		URL string `json:"url"`
		WS  string `json:"webSocketDebuggerUrl"`
	}
	if err = json.Unmarshal(body, &tabs); err != nil {
		t.Fatal(err)
	}
	for _, tab := range tabs {
		if !strings.Contains(tab.URL, needle) {
			continue
		}
		if result, err, handled := controlManagedPageCall(port, []cdpTarget{{Type: "page", WebSocketDebuggerUrl: tab.WS}}, method, params); handled {
			if err != nil {
				t.Fatal(err)
			}
			return result
		}
		conn, e := cdpDialWebSocket(tab.WS)
		if e != nil {
			t.Fatal(e)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(12 * time.Second))
		if e = conn.WriteJSON(cdpMessage{Id: 71, Method: method, Params: params}); e != nil {
			t.Fatal(e)
		}
		for {
			var result cdpResponse
			if e = conn.ReadJSON(&result); e != nil {
				t.Fatal(e)
			}
			if result.Id == 71 {
				if result.Error != nil {
					t.Fatal(result.Error)
				}
				return result.Result
			}
		}
	}
	t.Fatal("test target missing: ", needle)
	return nil
}

func controlTestOnlineDiagnostics(t *testing.T, a *App, profile *BrowserProfile, port int, w, h int) {
	t.Helper()
	page, err := a.ensureFingerprintCheckPageURL(profile.ProfileId)
	if err != nil {
		t.Fatal(err)
	}
	if err = createBrowserStartTarget(port, page); err != nil {
		t.Fatal(err)
	}
	needle := "fingerprint-check/"
	for deadline := time.Now().Add(8 * time.Second); ; {
		result := controlTestPageCall(t, port, needle, "Runtime.evaluate", map[string]any{"expression": "typeof collectLocalFingerprint", "returnByValue": true})
		value, _ := nestedString(result, "result", "value")
		if value == "function" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("online diagnostics script did not initialize")
		}
		time.Sleep(40 * time.Millisecond)
	}
	result := controlTestPageCall(t, port, needle, "Runtime.evaluate", map[string]any{"expression": "collectLocalFingerprint().then(r=>JSON.stringify(r))", "returnByValue": true, "awaitPromise": true})
	value, _ := nestedString(result, "result", "value")
	var report struct {
		Screen   struct{ Width, Height, OuterWidth, OuterHeight, InnerWidth, InnerHeight int }
		Advanced struct {
			WebglAvailable                                    bool
			WebglVendor, WebglRenderer, WebglHash, WebglError string
		}
	}
	if err = json.Unmarshal([]byte(value), &report); err != nil {
		t.Fatalf("online report: %v %v", err, result)
	}
	if report.Screen.Width != w || report.Screen.Height != h || report.Screen.OuterWidth <= 0 || report.Screen.OuterHeight <= 0 {
		t.Fatalf("online screen failure: %+v", report.Screen)
	}
	if report.Screen.InnerWidth > report.Screen.OuterWidth || report.Screen.InnerHeight > report.Screen.OuterHeight {
		t.Fatalf("viewport exceeds native window: %+v", report.Screen)
	}
	if !report.Advanced.WebglAvailable || report.Advanced.WebglVendor == "" || report.Advanced.WebglRenderer == "" || report.Advanced.WebglHash == "" {
		t.Fatalf("online WebGL failure: %+v", report.Advanced)
	}
	// The absence of GPU support must be reported, never hidden as fabricated data.
	blocked := controlTestPageCall(t, port, needle, "Runtime.evaluate", map[string]any{"expression": "(()=>{const original=HTMLCanvasElement.prototype.getContext;try{HTMLCanvasElement.prototype.getContext=function(){return null};return JSON.stringify(webglInfo())}finally{HTMLCanvasElement.prototype.getContext=original}})()", "returnByValue": true})
	value, _ = nestedString(blocked, "result", "value")
	if !strings.Contains(value, "creation returned null") || !strings.Contains(value, "\"available\":false") {
		t.Fatalf("missing WebGL failure diagnosis: %v", blocked)
	}
	t.Logf("Online diagnostics verified: screen=%dx%d outer=%dx%d WebGL=%s", w, h, report.Screen.OuterWidth, report.Screen.OuterHeight, report.Advanced.WebglRenderer)
}
