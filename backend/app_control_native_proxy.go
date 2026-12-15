package backend

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// Each browser gets a separate loopback listener. All target connections use
// the selected SOCKS5 dialer; system proxy settings and routes are untouched.
type controlNativeBridge struct {
	owner     *App
	server    *http.Server
	listener  net.Listener
	transport *http.Transport
	dial      func(context.Context, string, string) (net.Conn, error)
	mu        sync.Mutex
	closed    bool
	conns     map[net.Conn]struct{}
}

var controlNativeBridges sync.Map

func (b *controlNativeBridge) remember(c net.Conn) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		_ = c.Close()
		return false
	}
	b.conns[c] = struct{}{}
	return true
}
func (b *controlNativeBridge) forget(c net.Conn) { b.mu.Lock(); delete(b.conns, c); b.mu.Unlock() }
func (b *controlNativeBridge) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	conns := make([]net.Conn, 0, len(b.conns))
	for c := range b.conns {
		conns = append(conns, c)
	}
	b.mu.Unlock()
	_ = b.server.Close()
	b.transport.CloseIdleConnections()
	for _, c := range conns {
		_ = c.Close()
	}
}

type controlNativeConn struct {
	net.Conn
	b *controlNativeBridge
}

func (c *controlNativeConn) Close() error { c.b.forget(c); return c.Conn.Close() }
func (c *controlNativeConn) CloseWrite() error {
	if connection, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return connection.CloseWrite()
	}
	return c.Close()
}

func (b *controlNativeBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		if _, _, err := net.SplitHostPort(r.Host); err != nil {
			http.Error(w, "无效的连接目标", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		upstream, err := b.dial(ctx, "tcp", r.Host)
		cancel()
		if err != nil {
			http.Error(w, "上游 SOCKS5 代理连接失败", 502)
			return
		}
		defer upstream.Close()
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "连接升级不可用", 500)
			return
		}
		client, buffer, err := hijacker.Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		defer b.forget(client)
		if _, err = buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if buffer.Flush() != nil {
			return
		}
		done := make(chan struct{})
		go func() { defer close(done); _, _ = io.Copy(upstream, buffer); _ = upstream.Close() }()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
		if connection, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = connection.CloseWrite()
		} else {
			_ = upstream.Close()
		}
		<-done
		return
	}
	if r.URL.Scheme != "http" || r.URL.Host == "" {
		http.Error(w, "仅支持 HTTP 代理请求或 CONNECT", 400)
		return
	}
	request := r.Clone(r.Context())
	request.RequestURI = ""
	request.Header.Del("Proxy-Authorization")
	request.Header.Del("Proxy-Connection")
	response, err := b.transport.RoundTrip(request)
	if err != nil {
		http.Error(w, "上游 SOCKS5 代理连接失败", 502)
		return
	}
	defer response.Body.Close()
	for name, values := range response.Header {
		if strings.EqualFold(name, "Connection") || strings.EqualFold(name, "Proxy-Connection") {
			continue
		}
		for _, v := range values {
			w.Header().Add(name, v)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (a *App) acquireControlNativeProxy(profileID, proxyID, source string) (string, profileProxyBridgeRef, bool, error) {
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "socks5" || u.Hostname() == "" || u.Port() == "" {
		return "", profileProxyBridgeRef{}, false, fmt.Errorf("需要有效的 SOCKS5 地址")
	}
	var auth *xproxy.Auth
	if u.User != nil {
		password, _ := u.User.Password()
		auth = &xproxy.Auth{User: u.User.Username(), Password: password}
	}
	dialer, err := xproxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second})
	if err != nil {
		return "", profileProxyBridgeRef{}, false, fmt.Errorf("SOCKS5 连接初始化失败")
	}
	contextDialer, ok := dialer.(xproxy.ContextDialer)
	if !ok {
		return "", profileProxyBridgeRef{}, false, fmt.Errorf("SOCKS5 连接不支持超时控制")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", profileProxyBridgeRef{}, false, err
	}
	b := &controlNativeBridge{owner: a, listener: listener, conns: map[net.Conn]struct{}{}}
	b.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, e := contextDialer.DialContext(ctx, network, address)
		if e != nil {
			return nil, e
		}
		wrapped := &controlNativeConn{Conn: c, b: b}
		if !b.remember(wrapped) {
			return nil, net.ErrClosed
		}
		return wrapped, nil
	}
	b.transport = &http.Transport{DialContext: b.dial, MaxIdleConns: 8, MaxIdleConnsPerHost: 4, ResponseHeaderTimeout: 30 * time.Second}
	b.server = &http.Server{Handler: b, ReadHeaderTimeout: 10 * time.Second, ConnState: func(c net.Conn, state http.ConnState) {
		if state == http.StateNew {
			b.remember(c)
		}
		if state == http.StateClosed {
			b.forget(c)
		}
	}}
	key := generateUUID()
	controlNativeBridges.Store(key, b)
	go func() { _ = b.server.Serve(listener); b.close(); controlNativeBridges.Delete(key) }()
	return "http://" + listener.Addr().String(), newProfileProxyBridgeRef("native", key, proxyID, "native"), true, nil
}

func (a *App) controlStopNativeBridges() {
	controlNativeBridges.Range(func(key, value any) bool {
		b := value.(*controlNativeBridge)
		if b.owner == a {
			controlNativeBridges.Delete(key)
			b.close()
		}
		return true
	})
}
