package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestXmpUpdateSystemProxyAndDirectDownload(t *testing.T) {
	old := controlReadSystemProxy
	defer func() { controlReadSystemProxy = old }()
	var proxyHits, systemReads atomic.Int32
	payload := []byte(strings.Repeat("verified-update-", 1024))
	sum := sha256.Sum256(payload)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if r.URL.Host != "updates.invalid" {
			t.Errorf("unexpected proxy target %s", r.URL.Host)
		}
		w.Write(payload)
	}))
	defer proxy.Close()
	controlReadSystemProxy = func(string) (string, []string, error) { systemReads.Add(1); return proxy.URL, nil, nil }
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "*")
	client, err := controlUpdateNetworkClient("system://", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	a := controlTestApp(t)
	asset := AppUpdateAsset{Name: "system.zip", URL: "http://updates.invalid/releases/update.zip", SHA256: hex.EncodeToString(sum[:])}
	if err := a.downloadUpdatePackage(context.Background(), "2026.12.15.5", asset, client, func(string, int, string) {}); err != nil {
		t.Fatal(err)
	}
	if proxyHits.Load() != 1 || systemReads.Load() != 1 {
		t.Fatal("system proxy not used", proxyHits.Load(), systemReads.Load())
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(payload) }))
	defer target.Close()
	direct, err := controlUpdateNetworkClient("direct://", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer direct.CloseIdleConnections()
	asset.Name = "direct.zip"
	asset.URL = target.URL + "/release.zip"
	if err := a.downloadUpdatePackage(context.Background(), "2026.12.15.5", asset, direct, func(string, int, string) {}); err != nil {
		t.Fatal(err)
	}
	if proxyHits.Load() != 1 || systemReads.Load() != 1 {
		t.Fatal("direct read or used a proxy")
	}
	controlReadSystemProxy = func(string) (string, []string, error) { return "http://127.0.0.1:1", nil, nil }
	failed, _ := controlUpdateNetworkClient("system://", time.Second)
	defer failed.CloseIdleConnections()
	if _, err := failed.Get("http://updates.invalid/file"); err == nil {
		t.Fatal("failed proxy silently bypassed")
	}
	controlReadSystemProxy = func(string) (string, []string, error) { return "", nil, nil }
	noSystem, _ := controlUpdateNetworkClient("system://", time.Second)
	defer noSystem.CloseIdleConnections()
	r, err := noSystem.Get(target.URL)
	if err != nil {
		t.Fatal("disabled system proxy did not use direct", err)
	}
	r.Body.Close()
	controlReadSystemProxy = func(string) (string, []string, error) { return "", nil, fmt.Errorf("bad proxy") }
	bad, _ := controlUpdateNetworkClient("system://", time.Second)
	defer bad.CloseIdleConnections()
	if _, err := bad.Get(target.URL); err == nil {
		t.Fatal("invalid system proxy ignored")
	}
}

func TestXmpUpdateCheckUsesSelectedNetwork(t *testing.T) {
	old := controlReadSystemProxy
	defer func() { controlReadSystemProxy = old }()
	var reads atomic.Int32
	controlReadSystemProxy = func(string) (string, []string, error) {
		reads.Add(1)
		return "", nil, fmt.Errorf("configured system proxy unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/client/me" {
			fmt.Fprint(w, `{"username":"test"}`)
			return
		}
		fmt.Fprintf(w, `{"version":"2026.12.15.6","url":"https://xmp-download.mobml.com/releases/Ant-Browser-Windows-2026.12.15.6.zip","sha256":"%s"}`, strings.Repeat("a", 64))
	}))
	defer server.Close()
	t.Setenv("ANT_CONTROL_URL", server.URL)
	a := controlTestApp(t)
	a.version = "2026.12.15.4"
	controlSessions.Store(a, &controlSession{token: "fixture", done: make(chan struct{})})
	defer controlSessions.Delete(a)
	defer controlUpdateNetworkChoices.Delete(a)
	info := a.CheckAppUpdateVersion("direct://", "", "stable", "")
	if !info.OK || reads.Load() != 0 {
		t.Fatal("direct check used system proxy", info, reads.Load())
	}
	if a.controlUpdateNetworkMode() != "direct://" {
		t.Fatal("mode not remembered")
	}
	info = a.CheckAppUpdateVersion("system://", "", "stable", "")
	if info.OK || reads.Load() == 0 || !strings.Contains(info.Error, "连接失败") {
		t.Fatal("system check ignored selected proxy", info, reads.Load())
	}
}
