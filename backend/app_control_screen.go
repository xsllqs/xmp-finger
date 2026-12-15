package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type controlScreenFrame struct {
	SessionID string          `json:"sessionId"`
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`
}
type controlScreenTarget struct {
	Waiting       bool `json:"waitingForDebugger"`
	ParentSession string
	SessionID     string `json:"sessionId"`
	TargetInfo    struct {
		TargetID string `json:"targetId"`
		Type     string `json:"type"`
	} `json:"targetInfo"`
}
type controlScreenKey struct {
	app     *App
	profile string
}
type controlScreen struct {
	conn                *websocket.Conn
	writeMu             sync.Mutex
	mu                  sync.Mutex
	calls               map[int64]chan controlScreenFrame
	ready               map[string]chan error
	sessions            map[string]bool
	initialized         map[string]chan struct{}
	pageSessions        map[string]string
	next                atomic.Int64
	closing             atomic.Bool
	done                chan struct{}
	width, height, port int
	app                 *App
	nativeFingerprint   bool
}

var controlScreens sync.Map

// Reuse the owning browser connection for target creation. A short-lived second
// browser client can release a newly-created target's debugger-start throttle
// when it disconnects, before our screen initialization has completed.
func controlManagedBrowserCall(port int, method string, params map[string]any) (map[string]any, error, bool) {
	var screen *controlScreen
	controlScreens.Range(func(_, value any) bool {
		s := value.(*controlScreen)
		if s.port == port && !s.closing.Load() {
			screen = s
			return false
		}
		return true
	})
	if screen == nil {
		return nil, nil, false
	}
	var result map[string]any
	err := screen.call("", method, params, &result)
	return result, err, true
}

func controlManagedPageCall(port int, targets []cdpTarget, method string, params map[string]any) (map[string]any, error, bool) {
	var screen *controlScreen
	controlScreens.Range(func(_, value any) bool {
		s := value.(*controlScreen)
		if s.port == port && !s.closing.Load() {
			screen = s
			return false
		}
		return true
	})
	if screen == nil {
		return nil, nil, false
	}
	for _, target := range targets {
		if target.Type != "page" {
			continue
		}
		id := target.WebSocketDebuggerUrl[strings.LastIndex(target.WebSocketDebuggerUrl, "/")+1:]
		screen.mu.Lock()
		session := screen.pageSessions[id]
		ready := screen.initialized[session]
		screen.mu.Unlock()
		if session == "" || ready == nil {
			continue
		}
		select {
		case <-ready:
		case <-screen.done:
			return nil, fmt.Errorf("屏幕模拟连接已关闭"), true
		case <-time.After(10 * time.Second):
			return nil, fmt.Errorf("等待页面屏幕初始化超时"), true
		}
		screen.mu.Lock()
		active := screen.sessions[session]
		screen.mu.Unlock()
		if !active {
			continue
		}
		var result map[string]any
		err := screen.call(session, method, params, &result)
		if err != nil && strings.Contains(err.Error(), "Session with given id not found") {
			// Chrome rejected the command before execution, so moving to another
			// surviving page is safe even for navigation or cookie mutation calls.
			screen.mu.Lock()
			screen.sessions[session] = false
			if screen.pageSessions[id] == session {
				delete(screen.pageSessions, id)
			}
			screen.mu.Unlock()
			continue
		}
		return result, err, true
	}
	return nil, fmt.Errorf("没有已初始化的浏览器页面"), true
}

func (s *controlScreen) call(session, method string, params any, out any) error {
	if os.Getenv("ANT_SCREEN_TRACE") == "1" {
		fmt.Printf("SCREEN call %s session=%s\n", method, session)
	}
	id := s.next.Add(1)
	channel := make(chan controlScreenFrame, 1)
	s.mu.Lock()
	s.calls[id] = channel
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.calls, id); s.mu.Unlock() }()
	message := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		message["sessionId"] = session
	}
	s.writeMu.Lock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	err := s.conn.WriteJSON(message)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	select {
	case response := <-channel:
		if response.Error != nil {
			return fmt.Errorf("%s: %s", method, response.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(response.Result, out)
		}
		return nil
	case <-s.done:
		return fmt.Errorf("屏幕模拟连接已关闭")
	case <-time.After(6 * time.Second):
		return fmt.Errorf("%s 超时", method)
	}
}
func controlScreenAutoAttach(kind string) map[string]any {
	filter := []map[string]any{{"type": "iframe", "exclude": false}, {"exclude": true}}
	if kind == "tab" {
		filter = []map[string]any{{"type": "page", "exclude": false}, {"exclude": true}}
	}
	if kind == "browser" {
		// Attach directly to pages. Pausing the containing Tab target can leave
		// Chrome's native window uninitialized or race its child-page attachment.
		filter = []map[string]any{{"type": "page", "exclude": false}, {"exclude": true}}
	}
	return map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true, "filter": filter}
}
func (s *controlScreen) attach(target controlScreenTarget) {
	if os.Getenv("ANT_SCREEN_TRACE") == "1" {
		fmt.Printf("SCREEN attach type=%s target=%s session=%s parent=%s waiting=%t\n", target.TargetInfo.Type, target.TargetInfo.TargetID, target.SessionID, target.ParentSession, target.Waiting)
	}
	s.mu.Lock()
	if s.sessions[target.SessionID] {
		s.mu.Unlock()
		return
	}
	s.sessions[target.SessionID] = true
	if s.initialized == nil {
		s.initialized = map[string]chan struct{}{}
	}
	done := make(chan struct{})
	s.initialized[target.SessionID] = done
	if target.TargetInfo.Type == "page" {
		if s.pageSessions == nil {
			s.pageSessions = map[string]string{}
		}
		s.pageSessions[target.TargetInfo.TargetID] = target.SessionID
	}
	parentDone := s.initialized[target.ParentSession]
	ready := make(chan error, 1)
	s.ready[target.TargetInfo.TargetID] = ready
	s.mu.Unlock()
	go func() {
		defer close(done)
		session := target.SessionID
		var err error
		if target.TargetInfo.Type == "page" && !s.nativeFingerprint {
			// Native CDP metrics, not replacement JS getters. Apply while a new target
			// is paused, before its page scripts can read screen/viewport information.
			viewportWidth, viewportHeight := s.width, s.height-100
			// Windows may clamp the physical window. Keep the virtual monitor, but
			// never expose a viewport larger than the actual native outer window.
			var window struct {
				Bounds struct {
					Width  int `json:"width"`
					Height int `json:"height"`
				} `json:"bounds"`
			}
			if windowErr := s.call("", "Browser.getWindowForTarget", map[string]any{"targetId": target.TargetInfo.TargetID}, &window); windowErr == nil {
				if window.Bounds.Width > 0 && viewportWidth > window.Bounds.Width {
					viewportWidth = window.Bounds.Width
				}
				if window.Bounds.Height > 100 && viewportHeight > window.Bounds.Height-100 {
					viewportHeight = window.Bounds.Height - 100
				}
			}
			err = s.call(session, "Emulation.setDeviceMetricsOverride", map[string]any{"width": viewportWidth, "height": viewportHeight, "deviceScaleFactor": 1, "mobile": false, "screenWidth": s.width, "screenHeight": s.height, "positionX": 0, "positionY": 0, "screenOrientation": map[string]any{"type": "landscapePrimary", "angle": 0}}, nil)
		}
		if err == nil && (target.TargetInfo.Type == "page" || target.TargetInfo.Type == "iframe") {
			err = s.call(session, "Page.enable", map[string]any{}, nil)
		}
		if err == nil && target.TargetInfo.Type == "page" && !s.nativeFingerprint {
			err = s.call(session, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": s.frameScript(), "runImmediately": true}, nil)
		}
		if err == nil && target.TargetInfo.Type == "iframe" && !s.nativeFingerprint {
			script := s.frameScript()
			err = s.call(session, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script, "runImmediately": true}, nil)
		}
		if err == nil {
			err = s.call(session, "Target.setAutoAttach", controlScreenAutoAttach(target.TargetInfo.Type), nil)
		}
		// The tab target itself is paused by auto-attach as well as its page.
		if err == nil && parentDone != nil && target.TargetInfo.Type == "page" {
			select {
			case <-parentDone:
			case <-s.done:
				err = fmt.Errorf("屏幕模拟连接已关闭")
			case <-time.After(8 * time.Second):
				err = fmt.Errorf("标签页初始化超时")
			}
		}
		if err == nil {
			resumeErr := s.call(session, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
			if err == nil {
				err = resumeErr
			}
		}
		ready <- err
		s.mu.Lock()
		active := s.sessions[target.SessionID]
		s.mu.Unlock()
		if err != nil && !controlScreenTargetGone(err) && active {
			_ = s.call(session, "Runtime.runIfWaitingForDebugger", map[string]any{}, nil)
			s.app.emitRuntimeEvent("control:screen-error", "页面初始化异常，已保留页面："+err.Error())
		}
	}()
}
func (s *controlScreen) read() {
	defer close(s.done)
	for {
		var frame controlScreenFrame
		if err := s.conn.ReadJSON(&frame); err != nil {
			return
		}
		if frame.ID != 0 {
			s.mu.Lock()
			channel := s.calls[frame.ID]
			s.mu.Unlock()
			if channel != nil {
				channel <- frame
			}
			continue
		}
		if frame.Method == "Target.attachedToTarget" {
			var target controlScreenTarget
			if json.Unmarshal(frame.Params, &target) == nil {
				target.ParentSession = frame.SessionID
				s.attach(target)
			}
		}
		if frame.Method == "Target.detachedFromTarget" {
			var detached struct {
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(frame.Params, &detached) == nil {
				s.mu.Lock()
				s.sessions[detached.SessionID] = false
				for id, session := range s.pageSessions {
					if session == detached.SessionID {
						delete(s.pageSessions, id)
						delete(s.ready, id)
					}
				}
				s.mu.Unlock()
			}
		}
	}
}
func (s *controlScreen) close() { s.closing.Store(true); _ = s.conn.Close() }

func (a *App) controlPrepareScreenPlan(plan *browserStartPlan) {
	if plan.profile.CoreId == controlOfficialCoreID {
		plan.args = controlOfficialArgs(plan.args)
		a.controlPrepareGraphics(plan)
		return
	}
	a.controlPrepareGraphics(plan)
	if controlFuryBinary(plan.chromeBinaryPath) {
		plan.args = controlFuryLaunchArgs(plan.args)
	}
	w, h := controlScreenSize(plan.profile.FingerprintArgs)
	args := []string{}
	for _, arg := range plan.args {
		key := strings.SplitN(strings.ToLower(strings.TrimSpace(arg)), "=", 2)[0]
		if key != "--window-size" && key != "--force-device-scale-factor" {
			args = append(args, arg)
		}
	}
	// Insert flags before URL targets; Chrome accepts subsequent switches too,
	// but fixed ordering also keeps the runtime audit readable.
	plan.args = append([]string{fmt.Sprintf("--window-size=%d,%d", w, h), "--force-device-scale-factor=1"}, controlHTTPSArgs(args)...)
}
func controlDeferScreenTargets(launch, deferred []string, newTabs bool, restoring ...bool) ([]string, []string, bool) {
	for i, value := range launch {
		launch[i] = controlDefaultHTTPS(value)
	}
	for i, value := range deferred {
		deferred[i] = controlDefaultHTTPS(value)
	}
	if len(restoring) > 0 && restoring[0] {
		return nil, append(launch, deferred...), true
	}
	if len(deferred) > 0 {
		return []string{"about:blank"}, deferred, newTabs
	}
	targets := []string{}
	for _, value := range launch {
		if value != "about:blank" {
			targets = append(targets, value)
		}
	}
	return []string{"about:blank"}, targets, false
}

// Session restoration can destroy placeholder targets after enumeration. Reconcile
// fresh live targets instead of treating a stale snapshot as a startup failure.
func controlScreenTargetGone(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no target with given id") || strings.Contains(message, "no session with given id") || strings.Contains(message, "session with given id not found") || strings.Contains(message, "target closed") || strings.Contains(message, "session closed")
}
func (s *controlScreen) initializePages(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	completed := map[string]chan error{}
	for time.Now().Before(deadline) {
		var targets struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfos"`
		}
		if err := s.call("", "Target.getTargets", map[string]any{}, &targets); err != nil {
			return err
		}
		pages := 0
		settled := true
		for _, target := range targets.TargetInfos {
			if target.Type != "page" {
				continue
			}
			pages++
			s.mu.Lock()
			ready := s.ready[target.TargetID]
			s.mu.Unlock()
			if ready == nil {
				var attached struct {
					SessionID string `json:"sessionId"`
				}
				if err := s.call("", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil {
					if controlScreenTargetGone(err) {
						settled = false
						continue
					}
					return err
				}
				t := controlScreenTarget{SessionID: attached.SessionID}
				t.TargetInfo.TargetID = target.TargetID
				t.TargetInfo.Type = "page"
				s.attach(t)
				s.mu.Lock()
				ready = s.ready[target.TargetID]
				s.mu.Unlock()
			}
			if ready == nil {
				settled = false
				continue
			}
			if completed[target.TargetID] == ready {
				continue
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return fmt.Errorf("初始页面屏幕模拟超时")
			}
			timer := time.NewTimer(remaining)
			select {
			case err := <-ready:
				timer.Stop()
				if err != nil {
					if controlScreenTargetGone(err) {
						s.mu.Lock()
						if s.ready[target.TargetID] == ready {
							delete(s.ready, target.TargetID)
							delete(s.pageSessions, target.TargetID)
						}
						s.mu.Unlock()
						delete(completed, target.TargetID)
						settled = false
						continue
					}
					return err
				}
				completed[target.TargetID] = ready
			case <-s.done:
				timer.Stop()
				return fmt.Errorf("屏幕模拟连接已关闭")
			case <-timer.C:
				return fmt.Errorf("初始页面屏幕模拟超时")
			}
		}
		if pages > 0 && settled {
			// Validate once more: a target can disappear during its own initialization.
			var current struct {
				TargetInfos []struct {
					TargetID string `json:"targetId"`
					Type     string `json:"type"`
				} `json:"targetInfos"`
			}
			if err := s.call("", "Target.getTargets", map[string]any{}, &current); err != nil {
				return err
			}
			live := 0
			valid := true
			s.mu.Lock()
			for _, target := range current.TargetInfos {
				if target.Type == "page" {
					live++
					if completed[target.TargetID] == nil || completed[target.TargetID] != s.ready[target.TargetID] {
						valid = false
					}
				}
			}
			s.mu.Unlock()
			if live > 0 && valid {
				return nil
			}
		}
		select {
		case <-s.done:
			return fmt.Errorf("屏幕模拟连接已关闭")
		case <-time.After(30 * time.Millisecond):
		}
	}
	return fmt.Errorf("初始页面屏幕模拟超时，未找到完成初始化的活动页面")
}

func (a *App) controlStartScreen(profile *BrowserProfile, port int) error {
	// Fury configures screen, frames and workers inside the native engine.
	// The legacy CDP debugger pause/initialization is unnecessary here and can
	// interfere with cross-origin embedded widgets. Keep it only for legacy
	// cores that actually require CDP screen emulation.
	if profile.CoreId == controlOfficialCoreID || profile.CoreId == controlFuryCoreID {
		return nil
	}
	body, err := cdpGetEndpointBody(port, "/json/version")
	if err != nil {
		return err
	}
	var version cdpBrowserVersion
	if err = json.Unmarshal(body, &version); err != nil {
		return err
	}
	conn, err := cdpDialWebSocket(version.WebSocketDebuggerUrl)
	if err != nil {
		return err
	}
	w, h := controlScreenSize(profile.FingerprintArgs)
	s := &controlScreen{conn: conn, calls: map[int64]chan controlScreenFrame{}, ready: map[string]chan error{}, sessions: map[string]bool{}, done: make(chan struct{}), width: w, height: h, port: port, app: a}
	s.nativeFingerprint = profile.CoreId == controlFuryCoreID
	key := controlScreenKey{a, profile.ProfileId}
	if previous, loaded := controlScreens.Swap(key, s); loaded {
		previous.(*controlScreen).close()
	}
	go s.read()
	fail := func(err error) error { s.close(); controlScreens.CompareAndDelete(key, s); return err }
	if err = s.call("", "Target.setAutoAttach", controlScreenAutoAttach("browser"), nil); err != nil {
		return fail(err)
	}
	if err = s.initializePages(12 * time.Second); err != nil {
		return fail(err)
	}
	// Finish presenting the user-requested startup window. CPU/RDP rendering can
	// otherwise leave the initial widget pending behind its debug endpoint.
	_, _ = cdpCall(port, "Page.bringToFront", map[string]any{})
	go func() {
		<-s.done
		controlScreens.CompareAndDelete(key, s)
		if s.closing.Load() {
			return
		}
		a.browserMgr.Mutex.Lock()
		p := a.browserMgr.Profiles[profile.ProfileId]
		running := p != nil && p.Running && p.DebugPort == port && isBrowserProfileLive(p, a.browserMgr.BrowserProcesses[profile.ProfileId])
		a.browserMgr.Mutex.Unlock()
		if running {
			a.emitRuntimeEvent("control:screen-error", "屏幕初始化连接中断，浏览器窗口已保留")
		}
	}()
	return nil
}
func (a *App) controlStopScreens() {
	controlScreens.Range(func(key, value any) bool {
		k := key.(controlScreenKey)
		if k.app != a {
			return true
		}
		value.(*controlScreen).closing.Store(true)
		a.browserMgr.Mutex.Lock()
		p := a.browserMgr.Profiles[k.profile]
		running := p != nil && p.Running && p.DebugPort == value.(*controlScreen).port
		a.browserMgr.Mutex.Unlock()
		if running {
			_, _ = a.BrowserInstanceStop(k.profile)
		}
		value.(*controlScreen).close()
		controlScreens.Delete(k)
		return true
	})
}

func (s *controlScreen) frameScript() string {
	return fmt.Sprintf(`(()=>{if(top===self)return;const values={width:%d,height:%d,availWidth:%d,availHeight:%d,availLeft:0,availTop:0};for(const [key,value] of Object.entries(values)){const descriptor=Object.getOwnPropertyDescriptor(screen,key);Object.defineProperty(screen,key,{get:function(){return value},configurable:true,enumerable:descriptor?descriptor.enumerable:true})}if(typeof ScreenOrientation!=='undefined'){for(const [key,value] of Object.entries({type:'landscape-primary',angle:0})){try{Object.defineProperty(ScreenOrientation.prototype,key,{get:function(){return value},configurable:true})}catch{}}}})()`, s.width, s.height, s.width, s.height)
}
