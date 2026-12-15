package backend

import (
	"ant-chrome/backend/internal/browser"
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func controlTestSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestControlManagedUpdateAuthAndChecksum(t *testing.T) {
	a := controlTestApp(t)
	a.version = "2026.12.8.1"
	payload := []byte("test update package")
	release := controlUpdateRelease{Version: "2026.12.8.2", URL: "/downloads/releases/Ant-Browser-2026.12.8.2.zip", SHA256: controlTestSum(payload)}
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer updater-fixture" {
			http.Error(w, "unauthorized", 401)
			return
		}
		switch r.URL.Path {
		case "/api/client/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "fixture"})
		case "/api/client/update":
			_ = json.NewEncoder(w).Encode(release)
		default:
			hits++
			_, _ = w.Write(payload)
		}
	}))
	defer server.Close()
	t.Setenv("ANT_CONTROL_URL", server.URL)
	controlSessions.Store(a, &controlSession{token: "updater-fixture", done: make(chan struct{})})
	defer controlSessions.Delete(a)
	info := a.controlCheckUpdate("stable", "")
	if !info.OK || !info.UpdateAvailable {
		t.Fatal(info)
	}
	asset := info.Assets["windows-amd64"]
	client, err := a.controlUpdateHTTPClient(server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err = a.downloadUpdatePackage(context.Background(), release.Version, asset, client, func(string, int, string) {}); err != nil {
		t.Fatal(err)
	}
	if a.loadDownloadedUpdate().SHA256 != release.SHA256 || hits != 1 {
		t.Fatal("verified update metadata was not saved")
	}
	// Checksum enforcement is mandatory even when the old config disabled it.
	off := false
	a.config.Update.VerifyChecksum = &off
	asset.SHA256 = strings.Repeat("0", 64)
	if err = a.downloadUpdatePackage(context.Background(), release.Version, asset, client, func(string, int, string) {}); err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("bad checksum accepted: %v", err)
	}
	release.URL = "https://other.invalid/update.zip"
	if a.controlCheckUpdate("stable", "").OK {
		t.Fatal("foreign update origin accepted")
	}
	request, _ := http.NewRequest("GET", "http://other.invalid/downloads/releases/test.zip", nil)
	if _, err = client.Do(request); err == nil {
		t.Fatal("update token could escape to another host")
	}
	controlSessions.Delete(a)
	if a.controlCheckUpdate("stable", "").OK {
		t.Fatal("logged-out update check accepted")
	}
}

func controlTestArchive(t *testing.T, extra string) (string, map[string][]byte) {
	t.Helper()
	files := map[string][]byte{"Ant-Browser-Local.exe": []byte("new-client"), "runtime-lock.json": []byte("new-lock"), "chrome/bundled/chrome.exe": []byte("new-chrome"), "chrome/bundled/chrome.dll": []byte("new-kernel"), "config.yaml": []byte("must not replace user config")}
	if extra != "" {
		files[extra] = []byte("unsafe")
	}
	files["使用说明.txt"] = []byte("中文更新安装测试")
	manifest := controlPortableManifest{Version: "2026.12.8.2", Files: map[string]string{}}
	path := filepath.Join(t.TempDir(), "update.zip")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	for name, content := range files {
		manifest.Files[name] = controlTestSum(content)
		writer, e := z.Create("Ant-Browser-Local/" + name)
		if e != nil {
			t.Fatal(e)
		}
		_, _ = writer.Write(content)
	}
	data, _ := json.Marshal(manifest)
	writer, _ := z.Create("Ant-Browser-Local/managed-release.json")
	_, _ = writer.Write(data)
	_ = z.Close()
	_ = out.Close()
	return path, files
}

func TestControlPortableUpdateArchive(t *testing.T) {
	archive, files := controlTestArchive(t, "")
	stage, entries, err := controlStagePortableUpdate(archive, t.TempDir(), "2026.12.8.2")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(files)-1 {
		t.Fatal(entries)
	}
	if _, err = os.Stat(filepath.Join(stage, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("user config would be overwritten")
	}
	for _, entry := range entries {
		data, e := os.ReadFile(filepath.Join(stage, filepath.FromSlash(entry.Path)))
		if e != nil || controlTestSum(data) != entry.SHA256 {
			t.Fatal(entry, e)
		}
	}
	for _, unsafe := range []string{"../escape.exe", "data/ant.db", "chrome/bundled/.. /escape.exe", "chrome/bundled/CON.dll"} {
		archive, _ := controlTestArchive(t, unsafe)
		if _, _, err = controlStagePortableUpdate(archive, t.TempDir(), "2026.12.8.2"); err == nil {
			t.Fatalf("unsafe archive accepted: %s", unsafe)
		}
	}
}

func TestControlPublishedPortablePackage(t *testing.T) {
	archive := os.Getenv("ANT_TEST_UPDATE_PACKAGE")
	if archive == "" {
		t.Skip("full release package verification not enabled")
	}
	version := os.Getenv("ANT_TEST_UPDATE_VERSION")
	if version == "" {
		t.Fatal("ANT_TEST_UPDATE_VERSION is required for release verification")
	}
	stage, files, err := controlStagePortableUpdate(archive, t.TempDir(), version)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 20 {
		t.Fatal("full kernel bundle is missing")
	}
	var lock struct {
		Chromium struct {
			Bundled *bool `json:"bundled"`
		} `json:"chromium"`
		Fury struct {
			Version  string `json:"version"`
			CorePath string `json:"core_path"`
			EXE      string `json:"exe_sha256"`
			DLL      string `json:"dll_sha256"`
		} `json:"fury"`
	}
	data, err := os.ReadFile(filepath.Join(stage, "runtime-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.Chromium.Bundled != nil && !*lock.Chromium.Bundled {
		if _, e := os.Stat(filepath.Join(stage, "chrome", "bundled", "chrome.exe")); !os.IsNotExist(e) {
			t.Fatal("offline package contains legacy 150 browser", e)
		}
	} else {
		sum, e := sha256File(filepath.Join(stage, "chrome", "bundled", "chrome.dll"))
		if e != nil || sum != "2a2ca874e7944c9496888b07d56c8dd1ed76bf0a2b87c005874fe0a2729bbeed" {
			t.Fatal("legacy 150 repair mismatch", sum, e)
		}
	}
	if lock.Fury.Version != "" {
		if lock.Fury.Version != controlFuryVersion {
			t.Fatal("unexpected Fury version", lock.Fury.Version)
		}
		for file, want := range map[string]string{"chrome.exe": lock.Fury.EXE, "chrome.dll": lock.Fury.DLL} {
			got, e := sha256File(filepath.Join(stage, filepath.FromSlash(lock.Fury.CorePath), file))
			if e != nil || got != want {
				t.Fatal("Fury official core hash mismatch", file, got, e)
			}
		}
		a := controlTestApp(t)
		a.appRoot = stage
		a.browserMgr = browser.NewManager(a.config, stage)
		a.controlConfigureRuntimes()
		if err := a.controlRegisterBundledCore(); err != nil {
			t.Fatal("clean offline startup registration failed", err)
		}
		core, ok := a.browserMgr.GetDefaultCore()
		if !ok || core.CoreId != controlFuryCoreID {
			t.Fatal("clean package did not default to Fury")
		}
	}
}
