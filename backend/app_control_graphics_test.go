package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlGraphicsSelectsVerifiedFallback(t *testing.T) {
	for _, scenario := range []string{"native", "basic-adapter", "all-failed"} {
		t.Run(scenario, func(t *testing.T) {
			a := controlTestApp(t)
			binary := filepath.Join(t.TempDir(), "chrome.exe")
			_ = os.WriteFile(binary, []byte("fixture core"), 0600)
			old := controlGraphicsProbe
			defer func() { controlGraphicsProbe = old }()
			calls := []string{}
			controlGraphicsProbe = func(_, mode string, _ []string) controlGraphicsResult {
				calls = append(calls, mode)
				switch scenario {
				case "native":
					return controlGraphicsResult{Mode: mode, Available: true}
				case "basic-adapter":
					return controlGraphicsResult{Mode: mode, Available: true, SoftwareAdapter: mode == "native"}
				default:
					return controlGraphicsResult{Mode: mode, Error: "fixture driver unavailable"}
				}
			}
			makePlan := func() *browserStartPlan {
				return &browserStartPlan{chromeBinaryPath: binary, profile: &BrowserProfile{}, args: []string{"--fingerprint=606031630", "--proxy-server=http://127.0.0.1:8765"}}
			}
			plan := makePlan()
			a.controlPrepareGraphics(plan)
			text := strings.Join(plan.args, " ")
			if scenario == "basic-adapter" {
				for _, flag := range []string{"--disable-gpu-compositing", "--disable-gpu-rasterization", "--disable-direct-composition"} {
					if !strings.Contains(text, flag) {
						t.Fatal("software WebGL left accelerated window presentation enabled", text)
					}
				}
				if !strings.Contains(text, "--use-angle=swiftshader") || strings.Join(calls, ",") != "native,software" {
					t.Fatal(text, calls)
				}
			}
			if scenario == "native" && strings.Contains(text, "--use-angle") {
				t.Fatal("working GPU was overridden")
			}
			if scenario == "all-failed" && plan.profile.RuntimeWarning == "" {
				t.Fatal("missing graphics failure warning")
			}
			if strings.Contains(text, "--no-sandbox") || strings.Contains(text, "--disable-gpu-sandbox") || strings.Contains(text, "--enable-unsafe-swiftshader") {
				t.Fatal("renderer fallback weakened sandbox policy", text)
			}
			if !strings.Contains(text, "--fingerprint=606031630") || !strings.Contains(text, "--proxy-server=http://127.0.0.1:8765") {
				t.Fatal("renderer changed fingerprint/proxy config")
			}
			count := len(calls)
			a.controlPrepareGraphics(makePlan())
			if len(calls) != count {
				t.Fatal("cached choice was unnecessarily reprobed")
			}
			plan = makePlan()
			plan.args = append(plan.args, "--use-angle=d3d11")
			a.controlPrepareGraphics(plan)
			if len(calls) != count {
				t.Fatal("manual rendering flags were overridden")
			}
		})
	}
}

func TestControlGraphicsActualSoftwareRendering(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("actual bundled kernel not enabled")
	}
	binary := filepath.Join(root, "chrome/bundled/chrome.exe")
	result := controlProbeGraphics(binary, "software", []string{"--fingerprint=606031630", "--fingerprint-platform=windows"})
	if !result.Available {
		t.Fatalf("software WebGL1/2 rendering failed: %+v", result)
	}
}
