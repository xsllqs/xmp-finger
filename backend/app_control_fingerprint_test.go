package backend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestControlCommonGPUNativeTable(t *testing.T) {
	root := os.Getenv("ANT_BUNDLED_ROOT")
	if root == "" {
		t.Skip("actual bundled kernel not enabled")
	}
	expected := map[int]string{0: "Iris(R) Xe", 1: "Iris(R) Xe", 2: "Iris(R) Xe", 7: "RTX 3060 Laptop GPU", 8: "RTX 3060 (", 10: "RTX 3050 Laptop GPU"}
	seeds := []int{130000000, 130000001, 130000002, 130000007, 130000008, 130000010, 2147483647}
	for i := 0; i < 6; i++ {
		seed, err := controlRandomCommonFingerprintSeed()
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(seed)
		seeds = append(seeds, n)
	}
	for _, seed := range seeds {
		result := controlProbeGraphics(filepath.Join(root, "chrome/bundled/chrome.exe"), "software", []string{"--fingerprint=" + strconv.Itoa(seed), "--fingerprint-platform=windows"})
		want := expected[seed%13]
		if !result.Available || want == "" || !strings.Contains(result.WebGLRenderer, want) || result.WebGLRenderer != result.WebGL2Renderer {
			t.Fatalf("native common GPU mismatch seed=%d want=%s result=%+v", seed, want, result)
		}
		t.Logf("seed=%d renderer=%s", seed, result.WebGLRenderer)
	}
}

func TestControlFingerprintGeneration(t *testing.T) {
	a := controlTestApp(t)
	seen := map[string]bool{}
	var first []string
	for i := 0; i < 120; i++ {
		args, err := a.controlGenerateFingerprint([]string{"--lang=ja-JP", "--accept-lang=en-US,en", "--timezone=Asia/Tokyo", "--disable-spoofing=audio,canvas", "--fingerprint-gpu-vendor=bad"})
		if err != nil {
			t.Fatal(err)
		}
		seed := controlArg(args, "--fingerprint")
		if seen[seed] || seed == "" {
			t.Fatal("seed reused")
		}
		seen[seed] = true
		n, parseErr := strconv.Atoi(seed)
		if parseErr != nil || !controlCommonGPUSeed(n) {
			t.Fatal("non-common native GPU seed generated", seed)
		}
		w, h := controlScreenSize(args)
		if !((w == 1920 && h == 1080) || (w == 1536 && h == 864) || (w == 1366 && h == 768)) {
			t.Fatal("screen outside common pool", w, h)
		}
		if err = controlValidateScreen(args); err != nil {
			t.Fatal(err)
		}
		if controlArg(args, "--lang") != "ja-JP" || controlArg(args, "--accept-lang") != "ja-JP,ja" || controlArg(args, "--timezone") != "Asia/Tokyo" {
			t.Fatal("locale was randomized independently")
		}
		if controlArg(args, "--disable-spoofing") != "" || controlArg(args, "--fingerprint-brand-version") != controlKernelVersion {
			t.Fatal("unsupported or inconsistent flags generated")
		}
		if first == nil {
			first = args
		}
	}
	created, err := a.controlCreateFingerprint(BrowserProfileInput{FingerprintArgs: first})
	if err != nil {
		t.Fatal(err)
	}
	if controlArg(created.FingerprintArgs, "--fingerprint") != controlArg(first, "--fingerprint") {
		t.Fatal("unconsumed draft seed should remain stable")
	}
	// A second create using the same submitted draft must get a new identity,
	// including when the first manager write has not completed yet.
	duplicate, err := a.controlCreateFingerprint(BrowserProfileInput{FingerprintArgs: first})
	if err != nil {
		t.Fatal(err)
	}
	if controlArg(duplicate.FingerprintArgs, "--fingerprint") == controlArg(first, "--fingerprint") {
		t.Fatal("concurrent create reused seed")
	}
	data, err := os.ReadFile(a.resolveAppPath("data/fingerprint-seeds.json"))
	if err != nil {
		t.Fatal(err)
	}
	var history map[string]bool
	if err = json.Unmarshal(data, &history); err != nil {
		t.Fatal(err)
	}
	if !history[controlArg(created.FingerprintArgs, "--fingerprint")] {
		t.Fatal("used seed reservation not persisted")
	}
	for _, size := range []string{"1280,800", "1920,720", "0,0", "bad"} {
		if controlValidateScreen([]string{"--window-size=" + size}) == nil {
			t.Fatalf("invalid minimum accepted: %s", size)
		}
	}
	w, h := controlScreenSize([]string{"--window-size=800,600"})
	if w < 1366 || h < 768 {
		t.Fatal("legacy runtime screen below minimum")
	}
	if err = os.WriteFile(filepath.Join(a.appRoot, "data", "fingerprint-seeds.json"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = a.controlGenerateFingerprint(nil); err == nil {
		t.Fatal("corrupt history silently reset")
	}
}

func TestControlFingerprintCreateCopyAndStableUpdate(t *testing.T) {
	a := controlTestApp(t)
	first, err := a.BrowserProfileCreate(BrowserProfileInput{ProfileName: "First"})
	if err != nil {
		t.Fatal(err)
	}
	seed := controlArg(first.FingerprintArgs, "--fingerprint")
	if seed == "" {
		t.Fatal("create did not generate fingerprint")
	}
	input := BrowserProfileInput{ProfileName: "Updated", FingerprintArgs: first.FingerprintArgs, CoreId: first.CoreId, ProxyId: first.ProxyId, ProxyConfig: first.ProxyConfig, ProxyMode: first.ProxyMode}
	updated, err := a.BrowserProfileUpdate(first.ProfileId, input)
	if err != nil {
		t.Fatal(err)
	}
	if controlArg(updated.FingerprintArgs, "--fingerprint") != seed {
		t.Fatal("ordinary edit changed identity")
	}
	copied, err := a.BrowserProfileCopy(first.ProfileId, "Copied")
	if err != nil {
		t.Fatal(err)
	}
	if controlArg(copied.FingerprintArgs, "--fingerprint") == seed {
		t.Fatal("copy reused source identity")
	}
	if err = controlValidateScreen(copied.FingerprintArgs); err != nil {
		t.Fatal(err)
	}
}
