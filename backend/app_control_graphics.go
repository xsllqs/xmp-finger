package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type controlGraphicsResult struct {
	Mode            string `json:"mode"`
	Available       bool   `json:"available"`
	SoftwareAdapter bool   `json:"softwareAdapter,omitempty"`
	Error           string `json:"error,omitempty"`
	WebGLRenderer   string `json:"webglRenderer,omitempty"`
	WebGL2Renderer  string `json:"webgl2Renderer,omitempty"`
}

var controlGraphicsMu sync.Mutex
var controlGraphicsChecked = map[string]controlGraphicsResult{}
var controlGraphicsProbe = controlProbeGraphics

func controlGraphicsFlags(mode string) []string {
	switch mode {
	case "warp":
		return []string{"--use-gl=angle", "--use-angle=warp"}
	case "software":
		// SwiftShader supplies WebGL, but a remote/basic Windows adapter can still
		// fail the separate accelerated browser compositor (including its toolbar).
		// Keep WebGL alive while presenting the browser through software compositing.
		return []string{"--use-gl=angle", "--use-angle=swiftshader", "--disable-gpu-compositing", "--disable-gpu-rasterization", "--disable-direct-composition"}
	}
	return nil
}

// Check a disposable blank browser before choosing a renderer for the user's
// real profile. No driver changes, sandbox disabling or fabricated JS values.
func (a *App) controlPrepareGraphics(plan *browserStartPlan) {
	for _, arg := range plan.args {
		key := strings.ToLower(strings.SplitN(arg, "=", 2)[0])
		if key == "--use-angle" || key == "--use-gl" || key == "--disable-gpu" || key == "--disable-webgl" || key == "--disable-software-rasterizer" {
			return
		}
	}
	info, err := os.Stat(plan.chromeBinaryPath)
	if err != nil {
		return
	}
	key := fmt.Sprintf("software-compositor-v2|%s|%d|%d|%s", plan.chromeBinaryPath, info.Size(), info.ModTime().UnixNano(), os.Getenv("COMPUTERNAME"))
	sum := sha256.Sum256([]byte(key))
	key = hex.EncodeToString(sum[:])
	cachePath := a.resolveAppPath("data/graphics-renderers.json")
	checkKey := cachePath + "|" + key
	controlGraphicsMu.Lock()
	defer controlGraphicsMu.Unlock()
	result, exists := controlGraphicsChecked[checkKey]
	if !exists {
		saved := map[string]string{}
		if data, e := os.ReadFile(cachePath); e == nil {
			_ = json.Unmarshal(data, &saved)
		}
		order := []string{"native", "software", "warp"}
		if saved[key] == "warp" || saved[key] == "software" {
			order = append([]string{saved[key]}, order...)
		}
		seen := map[string]bool{}
		attempts := []controlGraphicsResult{}
		for index := 0; index < len(order); index++ {
			mode := order[index]
			if seen[mode] {
				continue
			}
			seen[mode] = true
			current := controlGraphicsProbe(plan.chromeBinaryPath, mode, plan.profile.FingerprintArgs)
			attempts = append(attempts, current)
			// A remote desktop Basic Render adapter may pass an offscreen probe but
			// fail visible WebGL surface binding. Prefer the fully software GL driver
			// instead of reusing that same D3D11 adapter in the real profile.
			if current.Available && !(mode == "native" && current.SoftwareAdapter) {
				result = current
				break
			}
			result = current
		}
		if result.Available {
			saved[key] = result.Mode
			if data, e := json.MarshalIndent(saved, "", "  "); e == nil {
				_ = os.MkdirAll(filepath.Dir(cachePath), 0700)
				_ = os.WriteFile(cachePath, data, 0600)
			}
		}
		diagnostics, _ := json.MarshalIndent(map[string]any{"selected": result, "attempts": attempts, "checkedAt": time.Now().UTC().Format(time.RFC3339)}, "", "  ")
		_ = os.MkdirAll(filepath.Dir(cachePath), 0700)
		_ = os.WriteFile(a.resolveAppPath("data/graphics-last-probe.json"), diagnostics, 0600)
		controlGraphicsChecked[checkKey] = result
	}
	if result.Available {
		plan.args = append(controlGraphicsFlags(result.Mode), plan.args...)
		if result.Mode != "native" {
			label := "Windows WARP"
			if result.Mode == "software" {
				label = "SwiftShader"
			}
			message := "基础/远程显卡或默认 WebGL 不可用，已通过 WebGL 绘制检查并启用 " + label
			if result.Mode == "software" {
				message += "；窗口使用软件合成"
			}
			suffix:="；保持沙箱及原生指纹伪装"
 if plan.profile.CoreId==controlOfficialCoreID{suffix="；保持沙箱，使用真实浏览器信息"}
 plan.profile.RuntimeWarning = joinBrowserStartWarnings(plan.profile.RuntimeWarning, message+suffix)
		}
	} else {
		plan.profile.RuntimeWarning = joinBrowserStartWarnings(plan.profile.RuntimeWarning, "未检测到可用 WebGL 渲染后端；详情见 data/graphics-last-probe.json")
	}
}

const controlGraphicsExpression = `JSON.stringify((()=>{const result={available:true,details:[]};for(const type of ['webgl','webgl2']){const c=document.createElement('canvas');c.width=16;c.height=16;const errors=[];c.addEventListener('webglcontextcreationerror',e=>errors.push(e.statusMessage));const gl=c.getContext(type,{preserveDrawingBuffer:true});if(!gl){result.available=false;result.details.push(type+': '+errors.join('; '));continue}gl.clearColor(.13,.26,.7,1);gl.clear(gl.COLOR_BUFFER_BIT);const pixel=new Uint8Array(4);gl.readPixels(0,0,1,1,gl.RGBA,gl.UNSIGNED_BYTE,pixel);if(gl.isContextLost()||gl.getError()!==0||pixel[3]!==255||pixel[2]<170||pixel[2]>185){result.available=false;result.details.push(type+': rendered pixel validation failed')}const lose=gl.getExtension('WEBGL_lose_context');if(lose)lose.loseContext()}return result})())`

func controlProbeGraphics(binary, mode string, fingerprint []string) (result controlGraphicsResult) {
	result.Mode = mode
	folder, err := os.MkdirTemp("", "ant-graphics-check-")
	if err != nil {
		result.Error = err.Error()
		return
	}
	defer func() {
		parent, _ := filepath.Abs(os.TempDir())
		absolute, _ := filepath.Abs(folder)
		relative, e := filepath.Rel(parent, absolute)
		if e == nil && filepath.Base(relative) == relative && strings.HasPrefix(relative, "ant-graphics-check-") {
			_ = os.RemoveAll(absolute)
		}
	}()
	args := []string{"--headless=new", "--user-data-dir=" + folder, "--remote-debugging-port=0", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-extensions"}
	args = append(args, controlGraphicsFlags(mode)...)
	for _, arg := range fingerprint {
		if strings.HasPrefix(arg, "--fingerprint=") || strings.HasPrefix(arg, "--fingerprint-platform=") || strings.HasPrefix(arg, "--fingerprint-brand=") {
			args = append(args, arg)
		}
	}
	command := exec.Command(binary, append(args, "about:blank")...)
	cleanup, prepareErr := controlPrepareFuryCommand(command, &BrowserProfile{ProfileName: "Ant graphics check", FingerprintArgs: fingerprint})
	if prepareErr != nil {
		result.Error = prepareErr.Error()
		return
	}
	defer cleanup()
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err = command.Start(); err != nil {
		result.Error = err.Error()
		return
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	port := 0
	defer func() {
		if port > 0 {
			_, _ = cdpBrowserCallResult(port, "Browser.close", map[string]any{})
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			controlStopGraphicsProbe(command)
			<-done
		}
		if !result.Available && result.Error == "" {
			result.Error = "图形探测失败"
		}
	}()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		data, e := os.ReadFile(filepath.Join(folder, "DevToolsActivePort"))
		if e == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			port, _ = strconv.Atoi(strings.TrimSpace(lines[0]))
			if port > 0 {
				break
			}
		}
		select {
		case waitErr := <-done:
			done <- waitErr
			result.Error = "图形探测内核提前退出：" + stderr.String()
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if port == 0 {
		result.Error = "图形探测内核启动超时"
		return
	}
	// Chrome may publish the endpoint before its initial page exists.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		response, e := cdpCall(port, "Runtime.evaluate", map[string]any{"expression": controlGraphicsExpression, "returnByValue": true})
		if e != nil {
			err = e
			time.Sleep(50 * time.Millisecond)
			continue
		}
		value, _ := nestedString(response, "result", "value")
		var observed struct {
			Available bool     `json:"available"`
			Details   []string `json:"details"`
		}
		if e = json.Unmarshal([]byte(value), &observed); e != nil {
			err = e
			break
		}
		result.Available = observed.Available
		if result.Available {
			identity, identityErr := cdpCall(port, "Runtime.evaluate", map[string]any{"expression": `JSON.stringify(['webgl','webgl2'].map(type=>{const c=document.createElement('canvas'),g=c.getContext(type);if(!g)return '';const d=g.getExtension('WEBGL_debug_renderer_info');const value=d?g.getParameter(d.UNMASKED_RENDERER_WEBGL):g.getParameter(g.RENDERER);const lose=g.getExtension('WEBGL_lose_context');if(lose)lose.loseContext();return value}))`, "returnByValue": true})
			if identityErr == nil {
				text, _ := nestedString(identity, "result", "value")
				var renderers []string
				if json.Unmarshal([]byte(text), &renderers) == nil && len(renderers) == 2 {
					result.WebGLRenderer = renderers[0]
					result.WebGL2Renderer = renderers[1]
				}
			}
		}
		result.Error = strings.Join(observed.Details, "; ")
		result.SoftwareAdapter = strings.Contains(strings.ToLower(result.Error), "microsoft basic render")
		if gpuInfo, gpuErr := cdpBrowserCallResult(port, "SystemInfo.getInfo", map[string]any{}); gpuErr == nil {
			encoded, _ := json.Marshal(gpuInfo["gpu"])
			var gpu struct {
				Devices []struct {
					VendorID     int    `json:"vendorId"`
					DeviceID     int    `json:"deviceId"`
					DeviceString string `json:"deviceString"`
				}
				AuxAttributes map[string]any `json:"auxAttributes"`
			}
			_ = json.Unmarshal(encoded, &gpu)
			if len(gpu.Devices) > 0 {
				first := gpu.Devices[0]
				if (first.VendorID == 0x1414 && first.DeviceID == 0x8c) || strings.Contains(strings.ToLower(first.DeviceString), "microsoft basic render") {
					result.SoftwareAdapter = true
				}
			}
			if renderer, ok := gpu.AuxAttributes["glRenderer"].(string); ok && strings.Contains(strings.ToLower(renderer), "microsoft basic render") {
				result.SoftwareAdapter = true
			}
		}
		return
	}
	result.Error = fmt.Sprintf("图形探测失败：%v", err)
	return
}
