package backend

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestXmpCreateAndUpdateProfileWithNativeAuthenticatedSocks(t *testing.T) {
	a := controlTestApp(t)
	a.controlConfigureRuntimes()
	entries := []BrowserProxy{{ProxyId: "ant-control-regression", ProxyName: "Assigned SOCKS5", ProxyConfig: "socks5://user:password@127.0.0.1:1080", PreferredKernel: "native"}}
	controlSessions.Store(a, &controlSession{token: "fixture", done: make(chan struct{}), proxies: entries, identity: &ControlIdentity{Username: "test"}})
	if err := a.controlStoreProxies(entries); err != nil {
		t.Fatal(err)
	}
	validation := a.ValidateProxyConfig("", entries[0].ProxyId)
	if !validation.Supported {
		t.Fatal("create-form validation failed:", validation.ErrorMsg)
	}
	profile, err := a.BrowserProfileCreate(BrowserProfileInput{ProfileName: "test regression", ProxyId: entries[0].ProxyId, ProxyConfig: entries[0].ProxyConfig, ProxyMode: "fixed"})
	if err != nil {
		t.Fatal("profile create failed:", err)
	}
	updated, err := a.BrowserProfileUpdate(profile.ProfileId, BrowserProfileInput{ProfileName: "test updated", ProxyId: entries[0].ProxyId, ProxyConfig: entries[0].ProxyConfig, ProxyMode: "fixed", FingerprintArgs: profile.FingerprintArgs, CoreId: profile.CoreId})
	if err != nil || updated.ProxyId != entries[0].ProxyId {
		t.Fatal("profile update failed:", updated, err)
	}
	address, ref, release, err := a.acquireBrowserProxyBridge(profile.ProfileId, profile.ProfileName, entries[0].ProxyId, entries[0].ProxyConfig, entries, "native")
	if err != nil || !release || ref.Engine != "native" || !strings.HasPrefix(address, "http://127.0.0.1:") {
		t.Fatal("full launch proxy validation failed", address, ref, err)
	}
	a.releaseProxyBridgeRef(ref)
}

func TestXmpControlUsesSystemProxyAndHonorsOverrides(t *testing.T) {
	original := controlReadSystemProxy
	defer func() { controlReadSystemProxy = original }()
	controlReadSystemProxy = func(string) (string, []string, error) { return "http://127.0.0.1:7897", []string{"*.internal"}, nil }
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	request, _ := http.NewRequest("GET", "https://xmp.mobml.com/api/client/me", nil)
	selected, err := controlProxyForRequest(request)
	if err != nil || selected == nil || selected.Host != "127.0.0.1:7897" {
		t.Fatal("system proxy was not used", selected, err)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8888")
	selected, err = controlProxyForRequest(request)
	if err != nil || selected.Host != "127.0.0.1:8888" {
		t.Fatal("explicit environment proxy was ignored", selected, err)
	}
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("NO_PROXY", "xmp.mobml.com")
	selected, err = controlProxyForRequest(request)
	if err != nil || selected != nil {
		t.Fatal("NO_PROXY was ignored", selected, err)
	}
}

func TestXmpLiveControlReachability(t *testing.T) {
	if os.Getenv("XMP_TEST_LIVE_CONTROL") != "1" {
		t.Skip("set XMP_TEST_LIVE_CONTROL for the live read-only control check")
	}
	t.Setenv("ANT_CONTROL_URL", "https://xmp.mobml.com")
	a := NewApp(t.TempDir())
	var identity ControlIdentity
	err := a.controlRequest("client/me", nil, &identity)
	var response *controlHTTPError
	if !errors.As(err, &response) || response.Status != 401 {
		t.Fatal("expected a reachable service with an unauthenticated 401", err)
	}
}

func TestXmpControlRequestRetriesReadButNeverLoginPost(t *testing.T) {
	var reads, posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			connection, _, _ := w.(http.Hijacker).Hijack()
			connection.Close()
			return
		}
		if reads.Add(1) == 1 {
			connection, _, _ := w.(http.Hijacker).Hijack()
			connection.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"username":"test"}`)
	}))
	defer server.Close()
	t.Setenv("ANT_CONTROL_URL", server.URL)
	a := NewApp(t.TempDir())
	var out ControlIdentity
	if err := a.controlRequest("client/me", nil, &out); err != nil || out.Username != "test" || reads.Load() != 2 {
		t.Fatal("transient read was not recovered", out, err, reads.Load())
	}
	if err := a.controlRequest("client/login", map[string]string{"username": "test"}, &out); err == nil || posts.Load() != 1 {
		t.Fatal("login POST was replayed", err, posts.Load())
	}
	message := controlNetworkError("https://xmp.mobml.com", &net.DNSError{Err: "lookup failed", Name: "xmp.mobml.com"}).Error()
	if !strings.Contains(message, "域名解析失败") || !strings.Contains(message, "xmp.mobml.com") {
		t.Fatal("missing useful network failure context", message)
	}
}
