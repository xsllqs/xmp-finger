package backend

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"sync"
	"time"
)

type controlVector struct {
	source controlProxy
	proxy  BrowserProxy
	cmd    *exec.Cmd
	done   chan struct{}
}
type controlVectorPool struct {
	mu    sync.Mutex
	peers map[int]*controlVector
}

var controlVectorPools sync.Map

// Set only by isolated compatibility tests for old unmarked API fixtures.
var controlLegacyFixtures bool
var controlPinPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var controlKeyPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// A Wails process exit must not leave authenticated local relay children behind.
func (a *App) controlReleaseLocalSession() {
	defer a.controlStopScreens()
	controlSyncMu.Lock()
	defer controlSyncMu.Unlock()
	a.controlStopNativeBridges()
	a.controlStopNowhereVectors()
	if value, ok := controlSessions.LoadAndDelete(a); ok {
		close(value.(*controlSession).done)
	}
}

func stopControlVector(vector *controlVector) {
	if vector == nil {
		return
	}
	if vector.cmd.Process != nil {
		_ = vector.cmd.Process.Kill()
	}
	select {
	case <-vector.done:
	case <-time.After(time.Second):
	}
}

func (a *App) controlStopNowhereVectors() {
	value, ok := controlVectorPools.LoadAndDelete(a)
	if !ok {
		return
	}
	pool := value.(*controlVectorPool)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	for id, vector := range pool.peers {
		stopControlVector(vector)
		delete(pool.peers, id)
	}
}

func (a *App) controlConvertProxies(items []controlProxy) ([]BrowserProxy, error) {
	value, _ := controlVectorPools.LoadOrStore(a, &controlVectorPool{peers: map[int]*controlVector{}})
	pool := value.(*controlVectorPool)
	pool.mu.Lock()
	defer pool.mu.Unlock()
	keep := map[int]bool{}
	for _, item := range items {
		if item.Protocol == "nowhere" {
			keep[item.ID] = true
		}
	}
	for id, old := range pool.peers {
		if !keep[id] {
			stopControlVector(old)
			delete(pool.peers, id)
		}
	}
	result := make([]BrowserProxy, 0, len(items))
	for _, item := range items {
		if item.Protocol != "nowhere" {
			if item.ID > 0 && item.Protocol == "socks5" && item.DeliveryMode == "direct" && item.Nowhere == nil {
				p, err := localSocks5Proxy(LocalSocks5Input{ID: fmt.Sprintf("ant-control-%d", item.ID), Name: item.Name, Host: item.Host, Port: item.Port, Username: item.Username, Password: item.Password})
				if err != nil {
					return nil, fmt.Errorf("后台直发 SOCKS5 信息无效：%w", err)
				}
				p.GroupName = "直发 SOCKS5 / " + item.Region
				result = append(result, p)
				continue
			}
			if !controlLegacyFixtures {
				return nil, fmt.Errorf("后台必须明确下发直发 SOCKS5 或 Nowhere 接入配置")
			}
			result = append(result, item.browserProxy())
			continue
		}
		if item.DeliveryMode != "" && item.DeliveryMode != "nowhere" {
			return nil, fmt.Errorf("后台代理分发模式与协议不一致")
		}
		if item.Nowhere == nil || !controlKeyPattern.MatchString(item.Nowhere.Key) || !controlPinPattern.MatchString(item.Nowhere.Pin) || item.Nowhere.Transport != "tcp" || item.Port < 1 || item.Port > 65535 || item.Host == "" {
			return nil, fmt.Errorf("后台 Nowhere 接入信息无效")
		}
		old := pool.peers[item.ID]
		if old != nil {
			alive := true
			select {
			case <-old.done:
				alive = false
			default:
			}
			peer := old.source.Nowhere
			sameGateway := old.source.Host == item.Host && old.source.Port == item.Port && peer != nil && peer.Key == item.Nowhere.Key && peer.Pin == item.Nowhere.Pin && peer.BindingID == item.Nowhere.BindingID && peer.Transport == item.Nowhere.Transport
			if alive && sameGateway {
				old.source = item
				old.proxy.ProxyName = item.Name
				old.proxy.DisplayHost = item.DisplayHost
				old.proxy.GroupName = "Nowhere / " + item.Nowhere.NodeName + " / " + item.Region
				result = append(result, old.proxy)
				continue
			}
			stopControlVector(old)
			delete(pool.peers, item.ID)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		user, password := "ant-vector", generateUUID()
		query := url.Values{"pin": []string{item.Nowhere.Pin}}
		// A role URL uses either authority port or carrier path, never both.
		host := item.Host
		if net.ParseIP(host) != nil && net.ParseIP(host).To4() == nil {
			host = "[" + host + "]"
		}
		endpoint := "vector://" + item.Nowhere.Key + "@" + host + "/tcp:" + strconv.Itoa(item.Port) + "?" + query.Encode() + "&in=" + url.QueryEscape(user) + ":" + url.QueryEscape(password) + "@127.0.0.1:" + strconv.Itoa(port)
		cmd := exec.Command(a.controlBundledPath(controlNowhereRelativePath(runtime.GOOS)), endpoint)
		hideWindow(cmd)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err = cmd.Start(); err != nil {
			return nil, fmt.Errorf("客户端 Nowhere 内核未能启动，请使用完整新版客户端")
		}
		vector := &controlVector{source: item, cmd: cmd, done: make(chan struct{})}
		go func() { _ = cmd.Wait(); close(vector.done) }()
		ready := false
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			select {
			case <-vector.done:
				stopControlVector(vector)
				return nil, fmt.Errorf("Nowhere Vector 已退出")
			default:
			}
			connection, e := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 100*time.Millisecond)
			if e == nil {
				connection.Close()
				ready = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !ready {
			stopControlVector(vector)
			return nil, fmt.Errorf("Nowhere 本地 SOCKS5 入口未就绪")
		}
		localURL := url.URL{Scheme: "socks5", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), User: url.UserPassword(user, password)}
		vector.proxy = BrowserProxy{ProxyId: fmt.Sprintf("ant-control-%d", item.ID), ProxyName: item.Name, DisplayHost: item.DisplayHost, ProxyConfig: localURL.String(), GroupName: "Nowhere / " + item.Nowhere.NodeName + " / " + item.Region, PreferredKernel: "native"}
		pool.peers[item.ID] = vector
		result = append(result, vector.proxy)
	}
	return result, nil
}
