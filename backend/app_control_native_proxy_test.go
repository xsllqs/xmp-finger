package backend

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ant-chrome/backend/internal/config"
	"ant-chrome/backend/internal/proxy"
)

func nativeSocksFixture(t *testing.T, user, password, target string) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	hits := &atomic.Int32{}
	go func() {
		for {
			c, e := listener.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				head := make([]byte, 2)
				if _, e = io.ReadFull(r, head); e != nil {
					return
				}
				methods := make([]byte, int(head[1]))
				if _, e = io.ReadFull(r, methods); e != nil {
					return
				}
				c.Write([]byte{5, 2})
				if _, e = io.ReadFull(r, head); e != nil {
					return
				}
				name := make([]byte, int(head[1]))
				io.ReadFull(r, name)
				n, _ := r.ReadByte()
				pass := make([]byte, int(n))
				io.ReadFull(r, pass)
				if string(name) != user || string(pass) != password {
					c.Write([]byte{1, 1})
					return
				}
				c.Write([]byte{1, 0})
				request := make([]byte, 4)
				if _, e = io.ReadFull(r, request); e != nil {
					return
				}
				var host string
				switch request[3] {
				case 1:
					b := make([]byte, 4)
					io.ReadFull(r, b)
					host = net.IP(b).String()
				case 3:
					n, _ := r.ReadByte()
					b := make([]byte, int(n))
					io.ReadFull(r, b)
					host = string(b)
				case 4:
					b := make([]byte, 16)
					io.ReadFull(r, b)
					host = net.IP(b).String()
				default:
					return
				}
				port := make([]byte, 2)
				io.ReadFull(r, port)
				_ = binary.BigEndian.Uint16(port)
				if host != "bridge.invalid" {
					return
				}
				up, e := net.DialTimeout("tcp", target, time.Second)
				if e != nil {
					return
				}
				defer up.Close()
				hits.Add(1)
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				done := make(chan struct{})
				go func() { io.Copy(up, r); up.Close(); close(done) }()
				io.Copy(c, up)
				c.Close()
				<-done
			}()
		}
	}()
	return listener.Addr().String(), hits
}

func TestXmpNativeSocksIsolationAndConnect(t *testing.T) {
	for _, identity := range []string{"alice", "bob"} {
		t.Run(identity, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, identity) }))
			defer target.Close()
			upstream, hits := nativeSocksFixture(t, identity, "private-password", strings.TrimPrefix(target.URL, "http://"))
			a := NewApp(t.TempDir())
			defer a.controlStopNativeBridges()
			raw := &url.URL{Scheme: "socks5", Host: upstream, User: url.UserPassword(identity, "private-password")}
			address, ref, release, err := a.acquireControlNativeProxy(identity, "account-"+identity, raw.String())
			if err != nil || !release || !ref.valid() {
				t.Fatal(address, ref, err)
			}
			parsed, _ := url.Parse(address)
			client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}, Timeout: 3 * time.Second}
			response, err := client.Get("http://bridge.invalid/account")
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if string(body) != identity {
				t.Fatal("account route mismatch", string(body))
			}
			connection, err := net.Dial("tcp", parsed.Host)
			if err != nil {
				t.Fatal(err)
			}
			connection.SetDeadline(time.Now().Add(3 * time.Second))
			fmt.Fprint(connection, "CONNECT bridge.invalid:443 HTTP/1.1\r\nHost: bridge.invalid:443\r\n\r\n")
			reader := bufio.NewReader(connection)
			connect, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
			if err != nil || connect.StatusCode != 200 {
				t.Fatal(connect, err)
			}
			fmt.Fprint(connection, "GET / HTTP/1.1\r\nHost: bridge.invalid\r\nConnection: close\r\n\r\n")
			result, err := http.ReadResponse(reader, &http.Request{Method: "GET"})
			if err != nil {
				t.Fatal(err)
			}
			body, _ = io.ReadAll(result.Body)
			result.Body.Close()
			connection.Close()
			if string(body) != identity || hits.Load() < 2 {
				t.Fatal("CONNECT escaped SOCKS5 route")
			}
			a.releaseProxyBridgeRef(ref)
			if c, e := net.DialTimeout("tcp", parsed.Host, 100*time.Millisecond); e == nil {
				c.Close()
				t.Fatal("listener survived release")
			}
		})
	}
}

func TestXmpNativeSocksFailsClosedWithoutMihomo(t *testing.T) {
	targetHits := atomic.Int32{}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { targetHits.Add(1) }))
	defer target.Close()
	upstream, _ := nativeSocksFixture(t, "account", "right-password", strings.TrimPrefix(target.URL, "http://"))
	a := NewApp(t.TempDir())
	defer a.controlStopNativeBridges()
	address, _, _, err := a.acquireControlNativeProxy("profile", "proxy", "socks5://account:wrong-password@"+upstream)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(address)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}, Timeout: time.Second}
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 502 || targetHits.Load() != 0 {
		t.Fatal("upstream failure fell back to direct")
	}
	cfg := config.DefaultConfig()
	a.config = cfg
	a.controlConfigureRuntimes()
	if cfg.Browser.DefaultConnectorType != "native" || cfg.Browser.ClashBinaryPath != "" {
		t.Fatal("Mihomo remained mandatory")
	}
	resolution, err := proxy.ResolveProxyKernelForConnector("socks5://u:p@127.0.0.1:1080", nil, "", "native")
	if err != nil || resolution.Kernel != "native" {
		t.Fatal(resolution, err)
	}
	if _, err = proxy.ResolveProxyKernelForConnector("direct://", nil, "", "native"); err == nil {
		t.Fatal("native connector allowed direct fallback")
	}
}

func TestXmpInstanceIgnoresSystemAndEnvironmentProxy(t *testing.T) {
	var unexpected atomic.Int32
	system := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { unexpected.Add(1); http.Error(w, "wrong proxy", 502) }))
	defer system.Close()
	t.Setenv("HTTP_PROXY", system.URL)
	t.Setenv("HTTPS_PROXY", system.URL)
	t.Setenv("ALL_PROXY", system.URL)
	previous := controlReadSystemProxy
	controlReadSystemProxy = func(string) (string, []string, error) { unexpected.Add(1); return system.URL, nil, nil }
	defer func() { controlReadSystemProxy = previous }()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ASSIGNED_PROXY_ONLY") }))
	defer target.Close()
	upstream, hits := nativeSocksFixture(t, "assigned-user", "assigned-password", strings.TrimPrefix(target.URL, "http://"))
	a := NewApp(t.TempDir())
	defer a.controlStopNativeBridges()
	address, _, _, err := a.acquireControlNativeProxy("isolated-profile", "assigned-proxy", "socks5://assigned-user:assigned-password@"+upstream)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(address)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}, Timeout: 3 * time.Second}
	response, err := client.Get("http://bridge.invalid/path")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "ASSIGNED_PROXY_ONLY" || hits.Load() == 0 || unexpected.Load() != 0 {
		t.Fatal("instance traffic used the system/environment proxy", string(body), hits.Load(), unexpected.Load())
	}
}

func TestXmpNativeFuryBrowser(t *testing.T) {
	core := os.Getenv("XMP_FURY_EXE")
	if core == "" {
		t.Skip("set XMP_FURY_EXE for the bundled fingerprint-browser smoke test")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "<html><body>XMP_NATIVE_PROXY_OK</body></html>")
	}))
	defer target.Close()
	upstream, hits := nativeSocksFixture(t, "fury", "secret", strings.TrimPrefix(target.URL, "http://"))
	a := NewApp(t.TempDir())
	defer a.controlStopNativeBridges()
	address, _, _, err := a.acquireControlNativeProxy("fury-profile", "fury-proxy", "socks5://fury:secret@"+upstream)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, core, "--headless=new", "--disable-gpu", "--no-first-run", "--disable-background-networking", "--disable-component-update", "--disable-quic", "--proxy-server="+address, "--user-data-dir="+filepath.Join(t.TempDir(), "profile"), "--dump-dom", "http://bridge.invalid/verify")
	cleanup, prepareErr := controlPrepareFuryCommand(command, &BrowserProfile{ProfileName: "Native CI", FingerprintArgs: []string{"--fingerprint=1", "--lang=en-US", "--window-size=1280,800"}})
	if prepareErr != nil {
		t.Fatal(prepareErr)
	}
	defer cleanup()
	output, err := command.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "XMP_NATIVE_PROXY_OK") || hits.Load() == 0 {
		t.Fatalf("fingerprint browser through authenticated SOCKS5: %v %s", err, output)
	}
}

func TestXmpNativeNowhereChain(t *testing.T) {
	binary := os.Getenv("XMP_NOWHERE_EXE")
	if binary == "" {
		t.Skip("set XMP_NOWHERE_EXE for real Nowhere validation")
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "NOWHERE_NATIVE_OK") }))
	defer target.Close()
	upstream, hits := nativeSocksFixture(t, "exit-user", "exit-pass", strings.TrimPrefix(target.URL, "http://"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	key := "00112233445566778899aabbccddeeff"
	portal := exec.Command(binary, fmt.Sprintf("portal://%s@127.0.0.1/tcp:%d?out=exit-user:exit-pass@%s", key, port, upstream))
	hideWindow(portal)
	if err = portal.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { portal.Process.Kill(); portal.Wait() }()
	pin := ""
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		probe := exec.Command(binary, "fingerprint", fmt.Sprintf("nowhere://%s@127.0.0.1:%d", key, port))
		hideWindow(probe)
		if data, e := probe.Output(); e == nil {
			pin = strings.TrimSpace(string(data))
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(pin) != 64 {
		t.Fatal("Portal certificate was not available")
	}
	a := NewApp(t.TempDir())
	defer a.controlStopNativeBridges()
	defer a.controlStopNowhereVectors()
	os.MkdirAll(a.resolveAppPath("bin"), 0755)
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(a.controlBundledPath(controlNowhereRelativePath(runtime.GOOS)), data, 0700); err != nil {
		t.Fatal(err)
	}
	items, err := a.controlConvertProxies([]controlProxy{{ID: 8, Name: "real Nowhere", Host: "127.0.0.1", Port: port, Protocol: "nowhere", DeliveryMode: "nowhere", Nowhere: &controlNowherePeer{Key: key, Pin: pin, Transport: "tcp", NodeName: "local test"}}})
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	address, _, _, err := a.acquireControlNativeProxy("nowhere-profile", items[0].ProxyId, items[0].ProxyConfig)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(address)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(parsed)}, Timeout: 10 * time.Second}
	response, err := client.Get("http://bridge.invalid/verify")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if string(body) != "NOWHERE_NATIVE_OK" || hits.Load() == 0 {
		t.Fatal("real Nowhere route failed", string(body))
	}
}
