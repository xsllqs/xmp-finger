package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlOfficialKeepsProfilesIsolated(t *testing.T) {
	a := controlTestApp(t)
	for _, name := range []string{"bin/mihomo.exe", "bin/nowhere.exe", controlOfficialPath + "/chrome.exe"} {
		path := a.resolveAppPath(name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	old := &BrowserProfile{ProfileId: "old", ProfileName: "Old", CoreId: ""}
	a.browserMgr.Profiles[old.ProfileId] = old
	a.controlConfigureRuntimes()
	if err := a.controlRegisterBundledCore(); err != nil {
		t.Fatal(err)
	}
	core, ok := a.browserMgr.GetDefaultCore()
	if !ok || core.CoreId != controlOfficialCoreID {
		t.Fatal("official-only test package has incorrect default", core)
	}
	if old.CoreId != "default" {
		t.Fatal("legacy data rebound to official Chrome")
	}
	created, err := a.controlCreateFingerprint(BrowserProfileInput{ProfileName: "Official", FingerprintArgs: []string{"--fingerprint=99", "--fingerprint-platform=macos", "--timezone=America/New_York", "--user-agent=fake", "--lang=en-US"}})
	if err != nil || created.CoreId != controlOfficialCoreID {
		t.Fatal(created, err)
	}
	for _, arg := range created.FingerprintArgs {
		if strings.Contains(arg, "fingerprint") || strings.Contains(arg, "timezone") || strings.Contains(arg, "user-agent") {
			t.Fatal("spoofing entered official profile", created)
		}
	}
	if _, err = a.controlUpdateFingerprint("old", BrowserProfileInput{CoreId: controlOfficialCoreID}); err == nil {
		t.Fatal("unsafe cross-core user data reuse allowed")
	}
}
func TestControlOfficialArgumentsKeepProxyAndSandbox(t *testing.T) {
	input := []string{"--proxy-server=http://127.0.0.1:1234", "--restore-last-session", "--fingerprint=123", "--fury-fp-file-handle=5", "--user-agent", "fake", "--lang=en-US", "https://example.com"}
	joined := strings.Join(controlOfficialArgs(input), " ")
	if strings.Contains(joined, "fake") || strings.Contains(joined, "fingerprint") || strings.Contains(joined, "fury") {
		t.Fatal(joined)
	}
	if !strings.Contains(joined, "--proxy-server=") || !strings.Contains(joined, "--restore-last-session") || strings.Contains(joined, "--no-sandbox") {
		t.Fatal(joined)
	}
}
