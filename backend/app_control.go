package backend

// Overlay for black-ant/Ant-Browser: tokens live only in Go memory.
import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type controlSession struct {
	token        string
	done         chan struct{}
	mu           sync.RWMutex
	proxies      []BrowserProxy
	locals       []BrowserProxy
	offlineSince time.Time
	identity     *ControlIdentity
	localPath    string
}

// May be set with -ldflags "-X ant-chrome/backend.controlDefaultURL=https://...".
var controlDefaultURL = "https://xmp.mobml.com"

var controlSessions sync.Map
var controlSyncMu sync.Mutex
var controlHTTP = &http.Client{Transport: newControlHTTPTransport(), Timeout: 10 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
	return fmt.Errorf("控制服务不允许重定向")
}}

func controlURL() (string, error) {
	base := strings.TrimRight(os.Getenv("ANT_CONTROL_URL"), "/")
	if base == "" {
		base = controlDefaultURL
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("ANT_CONTROL_URL 配置无效")
	}
	host := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1")) {
		return "", fmt.Errorf("远程控制服务必须使用 HTTPS")
	}
	return base, nil
}

func (a *App) controlRequest(path string, payload interface{}, out interface{}) error {
	return a.controlRequestWithClient(path, payload, out, controlHTTP)
}

func (a *App) controlRequestWithClient(path string, payload interface{}, out interface{}, client *http.Client) error {
	base, err := controlURL()
	if err != nil {
		return err
	}
	method := "GET"
	var body io.Reader
	if payload != nil {
		b, e := json.Marshal(payload)
		if e != nil {
			return e
		}
		body = bytes.NewReader(b)
		method = "POST"
	}
	req, err := http.NewRequest(method, base+"/api/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if value, ok := controlSessions.Load(a); ok {
		req.Header.Set("Authorization", "Bearer "+value.(*controlSession).token)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req = req.WithContext(ctx)
	var resp *http.Response
	for attempt := 0; attempt < 2; attempt++ {
		resp, err = client.Do(req)
		if err == nil || payload != nil || attempt == 1 || ctx.Err() != nil {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if err != nil {
		return controlNetworkError(base, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var message struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&message)
		return &controlHTTPError{resp.StatusCode, message.Error}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func controlNetworkError(base string, cause error) error {
	endpoint, _ := url.Parse(base)
	host := endpoint.Hostname()
	var dns *net.DNSError
	if errors.As(cause, &dns) {
		return fmt.Errorf("控制服务域名解析失败（%s），请检查 DNS 或网络后重试", host)
	}
	var cert x509.UnknownAuthorityError
	var name x509.HostnameError
	if errors.As(cause, &cert) || errors.As(cause, &name) {
		return fmt.Errorf("控制服务证书校验失败（%s），请联系管理员", host)
	}
	var network net.Error
	if errors.As(cause, &network) && network.Timeout() {
		return fmt.Errorf("控制服务连接超时（%s），请检查网络后重试", host)
	}
	return fmt.Errorf("控制服务连接失败（%s），请检查网络后重试", host)
}

type ControlIdentity struct {
	Username    string `json:"username"`
	Role        string `json:"role"`
	Expires     int64  `json:"expires"`
	DeviceLimit int    `json:"device_limit"`
}

func (a *App) ControlLogin(username, password string) (*ControlIdentity, error) {
	// A different account must never inherit an earlier account's open windows.
	if _, exists := controlSessions.Load(a); exists {
		if err := a.ControlLogout(); err != nil {
			return nil, err
		}
	}
	device, err := os.ReadFile(a.resolveAppPath("control-device.id"))
	if err != nil {
		// UUID is already provided by the upstream backend; device id is not a secret.
		id := generateUUID()
		if err = os.WriteFile(a.resolveAppPath("control-device.id"), []byte(id), 0600); err != nil {
			return nil, err
		}
		device = []byte(id)
	}
	var response struct {
		Token string `json:"token"`
	}
	if err = a.controlRequest("client/login", map[string]string{"username": username, "password": password, "device_id": strings.TrimSpace(string(device))}, &response); err != nil {
		return nil, err
	}
	session := &controlSession{token: response.Token, done: make(chan struct{})}
	controlSessions.Store(a, session)
	identity, err := a.ControlStatus()
	if err != nil {
		return nil, err
	}
	if err = a.controlLoadLocalProxies(session, identity.Username); err != nil {
		_ = a.controlInvalidate(session)
		return nil, err
	}
	if err = a.controlStoreProxies(a.controlProxySnapshot()); err != nil {
		_ = a.controlInvalidate(session)
		return nil, err
	}
	if err = a.ControlSyncProxies(); err != nil {
		_ = a.controlInvalidate(session)
		return nil, err
	}
	go a.controlMonitor(session)
	return identity, nil
}

func (a *App) ControlStatus() (*ControlIdentity, error) {
	return a.controlStatusWithClient(controlHTTP)
}

func (a *App) controlStatusWithClient(client *http.Client) (*ControlIdentity, error) {
	session, ok := controlSessions.Load(a)
	if !ok {
		return nil, fmt.Errorf("请先登录 Ant-Browser 账号")
	}
	var result ControlIdentity
	if err := a.controlRequestWithClient("client/me", nil, &result, client); err != nil {
		a.controlHandleConnectionError(session.(*controlSession), err)
		return nil, err
	}
	s := session.(*controlSession)
	s.mu.Lock()
	copy := result
	s.identity = &copy
	s.mu.Unlock()
	return &result, nil
}

func (a *App) ControlLogout() error {
	session, exists := controlSessions.Load(a)
	if !exists {
		return nil
	}
	var result map[string]interface{}
	err := a.controlRequest("logout", map[string]string{}, &result)
	if stopErr := a.controlInvalidate(session.(*controlSession)); stopErr != nil {
		return stopErr
	}
	return err
}

func (a *App) controlInvalidate(session *controlSession) error {
	controlSyncMu.Lock()
	if !controlSessions.CompareAndDelete(a, session) {
		controlSyncMu.Unlock()
		return nil
	}
	close(session.done)
	defer a.controlStopScreens()
	a.controlStopNowhereVectors()
	clearErr := a.controlStoreProxies([]BrowserProxy{})
	controlSyncMu.Unlock()
	if a.browserMgr == nil {
		return nil
	}
	a.browserMgr.Mutex.Lock()
	ids := make([]string, 0)
	for id, p := range a.browserMgr.Profiles {
		if p != nil && p.Running {
			ids = append(ids, id)
		}
	}
	a.browserMgr.Mutex.Unlock()
	var failures []string
	if clearErr != nil {
		failures = append(failures, "清理代理缓存: "+clearErr.Error())
	}
	for _, id := range ids {
		if _, err := a.BrowserInstanceStop(id); err != nil {
			failures = append(failures, id+": "+err.Error())
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("账号已锁定，但部分实例未能停止：%s", strings.Join(failures, "；"))
	}
	return nil
}

func (a *App) controlMonitor(session *controlSession) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-session.done:
			return
		case <-ticker.C:
			if current, ok := controlSessions.Load(a); !ok || current != session {
				return
			}
			if _, err := a.ControlStatus(); err != nil {
				continue
			}
			if err := a.ControlSyncProxies(); err != nil {
				a.controlHandleConnectionError(session, err)
				continue
			}
		}
	}
}

func (a *App) ControlServerURL() (string, error) { return controlURL() }

type controlProxy struct {
	DeliveryMode string              `json:"delivery_mode"`
	ID           int                 `json:"id"`
	Name         string              `json:"name"`
	Protocol     string              `json:"protocol"`
	Host         string              `json:"host"`
	DisplayHost  string              `json:"display_host"`
	Port         int                 `json:"port"`
	Username     string              `json:"username"`
	Password     string              `json:"password"`
	Region       string              `json:"region"`
	Nowhere      *controlNowherePeer `json:"nowhere,omitempty"`
}

type controlNowherePeer struct {
	Key       string `json:"key"`
	Pin       string `json:"pin"`
	BindingID int    `json:"binding_id"`
	NodeName  string `json:"node_name"`
	Transport string `json:"transport"`
}

func (p controlProxy) browserProxy() BrowserProxy {
	u := url.URL{Scheme: p.Protocol, Host: net.JoinHostPort(p.Host, strconv.Itoa(p.Port))}
	if p.Username != "" {
		u.User = url.UserPassword(p.Username, p.Password)
	}
	display := p.DisplayHost
	if display == "" {
		display = p.Host
	}
	return BrowserProxy{ProxyId: fmt.Sprintf("ant-control-%d", p.ID), ProxyName: p.Name, DisplayHost: display, ProxyConfig: u.String(), GroupName: "Ant Control / " + p.Region, PreferredKernel: "native"}
}
func (a *App) controlProxies() ([]BrowserProxy, error) {
	if _, ok := controlSessions.Load(a); !ok {
		return nil, fmt.Errorf("请先登录 Ant-Browser 账号")
	}
	var response struct {
		Items []controlProxy `json:"items"`
	}
	if err := a.controlRequest("client/proxies", nil, &response); err != nil {
		return nil, err
	}
	return a.controlConvertProxies(response.Items)
}

func (a *App) ControlSyncProxies() error {
	controlSyncMu.Lock()
	defer controlSyncMu.Unlock()
	value, ok := controlSessions.Load(a)
	if !ok {
		return fmt.Errorf("请先登录 Ant-Browser 账号")
	}
	session := value.(*controlSession)
	granted, err := a.controlProxies()
	if err != nil {
		return err
	}
	session.mu.RLock()
	previous := append([]BrowserProxy{}, session.proxies...)
	session.mu.RUnlock()
	active := map[string]string{}
	for _, p := range granted {
		active[p.ProxyId] = p.ProxyConfig
	}
	removed := map[string]bool{}
	for _, p := range previous {
		if active[p.ProxyId] != p.ProxyConfig {
			removed[p.ProxyId] = true
		}
	}
	a.controlPauseProxyBridges(removed)
	session.mu.RLock()
	unchanged := reflect.DeepEqual(session.proxies, granted)
	session.mu.RUnlock()
	if unchanged {
		return nil
	}
	if err = a.controlStoreProxies(append(append([]BrowserProxy{}, granted...), session.locals...)); err != nil {
		return err
	}
	session.mu.Lock()
	session.proxies = append([]BrowserProxy{}, granted...)
	session.mu.Unlock()
	a.emitRuntimeEvent("control:proxies", len(granted))
	return nil
}

func (a *App) controlProxySnapshot() []BrowserProxy {
	value, ok := controlSessions.Load(a)
	if !ok {
		return []BrowserProxy{}
	}
	session := value.(*controlSession)
	session.mu.RLock()
	defer session.mu.RUnlock()
	return append(append([]BrowserProxy{}, session.proxies...), session.locals...)
}

func (a *App) controlProxyGroups() []string {
	seen := map[string]bool{}
	groups := []string{}
	for _, p := range a.controlProxySnapshot() {
		if p.GroupName != "" && !seen[p.GroupName] {
			seen[p.GroupName] = true
			groups = append(groups, p.GroupName)
		}
	}
	sort.Strings(groups)
	return groups
}

func (a *App) controlProxyGroup(name string) []BrowserProxy {
	result := []BrowserProxy{}
	for _, p := range a.controlProxySnapshot() {
		if p.GroupName == name {
			result = append(result, p)
		}
	}
	return result
}

// Called before the upstream start path takes the browser-manager lock.
// Fetch grants on every launch and force the server-owned connection string.
func (a *App) controlAuthorizeStart(input browserStartInput) (browserStartInput, error) {
	for _, arg := range input.ExtraLaunchArgs {
		flag := strings.SplitN(strings.ToLower(strings.TrimSpace(arg)), "=", 2)[0]
		if flag == "--proxy-server" || flag == "--no-proxy-server" || flag == "--proxy-pac-url" || flag == "--proxy-bypass-list" {
			return input, fmt.Errorf("受管客户端不允许覆盖代理启动参数")
		}
	}
	if err := a.ControlSyncProxies(); err != nil {
		return input, err
	}
	granted := a.controlProxySnapshot()
	if input.ForceDirectProxy {
		return input, fmt.Errorf("受管客户端不允许直连启动")
	}
	a.browserMgr.Mutex.Lock()
	profile := a.browserMgr.Profiles[input.ProfileID]
	id := ""
	if profile != nil {
		id = profile.ProxyId
	}
	a.browserMgr.Mutex.Unlock()
	if input.TemporaryProxyID != "" {
		id = input.TemporaryProxyID
	}
	for _, p := range granted {
		if p.ProxyId == id {
			input.TemporaryProxyID = p.ProxyId
			input.TemporaryProxyConfig = p.ProxyConfig
			return a.controlEnvironmentProtectLaunch(input)
		}
	}
	return input, fmt.Errorf("该实例未绑定有效的授权代理，请同步代理并重新选择")
}

type controlHTTPError struct {
	Status  int
	Message string
}

func (e *controlHTTPError) Error() string {
	return fmt.Sprintf("控制服务拒绝请求 (%d): %s", e.Status, e.Message)
}
func (a *App) ControlHasSession() bool { _, ok := controlSessions.Load(a); return ok }

// Automatic failures retain the current workspace and browser windows. Only
// explicit logout uses controlInvalidate and closes instances.
func (a *App) controlHandleConnectionError(session *controlSession, err error) {
	current, ok := controlSessions.Load(a)
	if !ok || current != session {
		return
	}
	var rejected *controlHTTPError
	definitive := errors.As(err, &rejected) && (rejected.Status == 401 || rejected.Status == 403)
	message := "暂时无法核验授权，浏览器与登录界面保持不变，正在重试：" + err.Error()
	if definitive {
		session.mu.Lock()
		ids := map[string]bool{}
		for _, p := range session.proxies {
			ids[p.ProxyId] = true
		}
		session.mu.Unlock()
		a.controlPauseProxyBridges(ids)
		a.controlStopNowhereVectors()
		message = "授权已失效或被禁用，浏览器窗口保持打开，受管代理已暂停，列表保留上次同步的资源；请核查账号，必要时手动重新登录：" + err.Error()
	}
	a.emitRuntimeEvent("control:connection-warning", message)
}

func (a *App) controlPreserveBrowserWindows() bool { return true }

// Cached identity restores only the workspace display; it grants no permissions.
func (a *App) ControlWorkspaceIdentity() *ControlIdentity {
	value, ok := controlSessions.Load(a)
	if !ok {
		return nil
	}
	s := value.(*controlSession)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.identity == nil {
		return nil
	}
	copy := *s.identity
	return &copy
}
