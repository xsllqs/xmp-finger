package backend

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const controlKernelVersion = "150.0.7871.186"

var controlFingerprintMu sync.Mutex

// Common desktop CSS screen sizes; every choice meets the requested minimum.
// Statcounter worldwide desktop, November 2026: 1920x1080, 1536x864, 1366x768.
var controlFingerprintScreens = [][2]int{{1920, 1080}, {1536, 864}, {1366, 768}}

// Verified against the bundled 150.0.7871.186 native GPU table, WebGL1/2:
// seed modulo 13 selects the renderer. Keep Iris Xe (three device variants),
// RTX 3060 desktop/laptop and RTX 3050 laptop. No JS GPU overrides are used.
// Revalidate this table before changing the bundled fingerprint kernel.
func controlCommonGPUSeed(seed int) bool {
	switch seed % 13 {
	case 0, 1, 2, 7, 8, 10:
		return seed > 0 && seed <= 2147483647
	}
	return false
}

func controlRandomCommonFingerprintSeed() (string, error) {
	for {
		n, err := controlRandomIndex(2147483647)
		if err != nil {
			return "", err
		}
		if controlCommonGPUSeed(n + 1) {
			return strconv.Itoa(n + 1), nil
		}
	}
}

func controlArg(args []string, key string) string {
	value := ""
	for _, arg := range args {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(arg)), key+"=") {
			value = strings.TrimSpace(strings.SplitN(arg, "=", 2)[1])
		}
	}
	return value
}
func controlSetArg(args []string, key, value string) []string {
	out := []string{}
	for _, arg := range args {
		if strings.SplitN(strings.ToLower(strings.TrimSpace(arg)), "=", 2)[0] != key {
			out = append(out, arg)
		}
	}
	return append(out, key+"="+value)
}
func controlScreenSize(args []string) (int, int) {
	w, h := 1366, 768
	if raw := controlArg(args, "--window-size"); raw != "" {
		_, _ = fmt.Sscanf(raw, "%d,%d", &w, &h)
	}
	if w < 1366 {
		w = 1366
	}
	if h < 768 {
		h = 768
	}
	if w > 7680 {
		w = 7680
	}
	if h > 4320 {
		h = 4320
	}
	return w, h
}
func controlValidateScreen(args []string) error {
	raw := controlArg(args, "--window-size")
	if raw == "" {
		return nil
	}
	var w, h int
	if _, err := fmt.Sscanf(raw, "%d,%d", &w, &h); err != nil || fmt.Sprintf("%d,%d", w, h) != raw || w < 1366 || h < 768 || w > 7680 || h > 4320 {
		return fmt.Errorf("模拟显示器须为宽,高，至少 1366×768，最大 7680×4320")
	}
	return nil
}
func controlRandomIndex(size int) (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(size)))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()), nil
}

// Persist reservations, including abandoned drafts, so repeated button presses
// never reuse a previously issued local seed. Profile IDs/history stay local.
func (a *App) controlReserveSeed(preferred string, forceNew bool) (string, error) {
	controlFingerprintMu.Lock()
	defer controlFingerprintMu.Unlock()
	path := a.resolveAppPath("data/fingerprint-seeds.json")
	used := map[string]bool{}
	if data, err := os.ReadFile(path); err == nil {
		if err = json.Unmarshal(data, &used); err != nil {
			return "", fmt.Errorf("指纹种子历史损坏：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	current := map[string]bool{}
	if a.browserMgr != nil {
		a.browserMgr.Mutex.Lock()
		for _, p := range a.browserMgr.Profiles {
			if p != nil {
				if seed := controlArg(p.FingerprintArgs, "--fingerprint"); seed != "" {
					used[seed] = true
					current[seed] = true
				}
			}
		}
		a.browserMgr.Mutex.Unlock()
	}
	seed := preferred
	if forceNew || seed == "" || used[seed] || current[seed] {
		for {
			candidate, err := controlRandomCommonFingerprintSeed()
			if err != nil {
				return "", err
			}
			seed = candidate
			if _, exists := used[seed]; !exists {
				break
			}
		}
	}
	used[seed] = !forceNew
	data, err := json.Marshal(used)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".fingerprint-*")
	if err != nil {
		return "", err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return "", err
	}
	if err = temp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(name, path); err != nil {
		return "", err
	}
	return seed, nil
}

func (a *App) controlGenerateFingerprint(args []string) ([]string, error) {
	seed, err := a.controlReserveSeed("", true)
	if err != nil {
		return nil, err
	}
	screenIndex, err := controlRandomIndex(len(controlFingerprintScreens))
	if err != nil {
		return nil, err
	}
	cpuIndex, err := controlRandomIndex(4)
	if err != nil {
		return nil, err
	}
	lang := controlArg(args, "--lang")
	if lang == "" {
		lang = "en-US"
	}
	accept := controlArg(args, "--accept-lang")
	if !strings.EqualFold(strings.Split(accept, ",")[0], lang) {
		accept = lang
		primary := strings.Split(lang, "-")[0]
		if primary != lang {
			accept += "," + primary
		}
	}
	zone := controlArg(args, "--timezone")
	if zone == "" || zone == "system" {
		zone = "America/Los_Angeles"
	}
	screen := controlFingerprintScreens[screenIndex]
	return []string{"--fingerprint=" + seed, "--fingerprint-brand=Chrome", "--fingerprint-brand-version=" + controlKernelVersion, "--fingerprint-platform=windows", "--fingerprint-platform-version=10.0.0", "--lang=" + lang, "--accept-lang=" + accept, "--timezone=" + zone, fmt.Sprintf("--window-size=%d,%d", screen[0], screen[1]), fmt.Sprintf("--fingerprint-hardware-concurrency=%d", []int{4, 8, 12, 16}[cpuIndex]), "--disable-non-proxied-udp"}, nil
}
func (a *App) ControlGenerateFingerprint(args []string) ([]string, error) {
	return a.ControlGenerateFingerprintForCore(args, "")
}

func (a *App) controlFingerprintVersion(coreID string) (string, error) {
	if coreID == controlFuryCoreID || (coreID == "" && a.controlFuryAvailable()) {
		return controlFuryVersion, nil
	}
	version, found := a.fingerprintReportChromeVersion("", coreID)
	if found && parseChromeMajor(version) > 0 {
		return version, nil
	}
	if coreID == "" || coreID == "default" {
		return controlKernelVersion, nil
	}
	return "", fmt.Errorf("无法确认所选内核版本，请先检查内核路径和版本信息")
}

func (a *App) ControlGenerateFingerprintForCore(args []string, coreID string) ([]string, error) {
	if coreID == controlOfficialCoreID {
		return nil, fmt.Errorf("官方内核使用真实系统和硬件信息，不生成模拟指纹")
	}
	if _, err := a.ControlStatus(); err != nil {
		return nil, err
	}
	version, err := a.controlFingerprintVersion(coreID)
	if err != nil {
		return nil, err
	}
	generated, err := a.controlGenerateFingerprint(args)
	if err != nil {
		return nil, err
	}
	if coreID == controlFuryCoreID || (coreID == "" && a.controlFuryAvailable()) {
		generated = controlFuryFingerprintArgs(generated)
	}
	return controlSetArg(generated, "--fingerprint-brand-version", version), nil
}
func (a *App) controlCreateFingerprint(input BrowserProfileInput) (BrowserProfileInput, error) {
	if input.CoreId == "" && !a.controlFuryAvailable() && a.controlOfficialAvailable() {
		input.CoreId = controlOfficialCoreID
	}
	if input.CoreId == controlOfficialCoreID {
		input.FingerprintArgs = controlOfficialProfileArgs(input.FingerprintArgs)
		return input, controlValidateScreen(input.FingerprintArgs)
	}
	if input.CoreId == "" && a.controlFuryAvailable() {
		input.CoreId = controlFuryCoreID
	}
	if controlArg(input.FingerprintArgs, "--fingerprint") == "" {
		args, err := a.controlGenerateFingerprint(input.FingerprintArgs)
		if err != nil {
			return input, err
		}
		input.FingerprintArgs = args
	}
	seed := controlArg(input.FingerprintArgs, "--fingerprint")
	n, err := strconv.ParseInt(seed, 10, 64)
	if err != nil || n < 1 || n > 2147483647 {
		return input, fmt.Errorf("指纹种子须为 1–2147483647 的整数")
	}
	if err = controlValidateScreen(input.FingerprintArgs); err != nil {
		return input, err
	}
	seed, err = a.controlReserveSeed(seed, false)
	if err != nil {
		return input, err
	}
	input.FingerprintArgs = controlSetArg(input.FingerprintArgs, "--fingerprint", seed)
	if controlArg(input.FingerprintArgs, "--window-size") == "" {
		input.FingerprintArgs = append(input.FingerprintArgs, "--window-size=1366,768")
	}
	if controlArg(input.FingerprintArgs, "--fingerprint-brand") == "Chrome" {
		version, versionErr := a.controlFingerprintVersion(input.CoreId)
		if versionErr != nil {
			return input, versionErr
		}
		input.FingerprintArgs = controlSetArg(input.FingerprintArgs, "--fingerprint-brand-version", version)
	}
	if input.CoreId == controlFuryCoreID {
		input.FingerprintArgs = controlFuryFingerprintArgs(input.FingerprintArgs)
	}
	return input, nil
}

func (a *App) controlUpdateFingerprint(id string, input BrowserProfileInput) (BrowserProfileInput, error) {
	a.browserMgr.Mutex.Lock()
	previous := a.browserMgr.Profiles[id]
	crossing := previous != nil && previous.CoreId != input.CoreId && (previous.CoreId == controlOfficialCoreID || input.CoreId == controlOfficialCoreID)
	a.browserMgr.Mutex.Unlock()
	if crossing {
		return input, controlOfficialSwitchError()
	}
	if input.CoreId == controlOfficialCoreID {
		input.FingerprintArgs = controlOfficialProfileArgs(input.FingerprintArgs)
		return input, controlValidateScreen(input.FingerprintArgs)
	}

	if err := controlValidateScreen(input.FingerprintArgs); err != nil {
		return input, err
	}
	a.browserMgr.Mutex.Lock()
	old := a.browserMgr.Profiles[id]
	oldSeed := ""
	if old != nil {
		oldSeed = controlArg(old.FingerprintArgs, "--fingerprint")
	}
	a.browserMgr.Mutex.Unlock()
	if oldSeed != "" && oldSeed == controlArg(input.FingerprintArgs, "--fingerprint") {
		if input.CoreId == controlFuryCoreID {
			input.FingerprintArgs = controlFuryFingerprintArgs(input.FingerprintArgs)
		}
		if controlArg(input.FingerprintArgs, "--fingerprint-brand") == "Chrome" {
			version, err := a.controlFingerprintVersion(input.CoreId)
			if err != nil {
				return input, err
			}
			input.FingerprintArgs = controlSetArg(input.FingerprintArgs, "--fingerprint-brand-version", version)
		}
		return input, nil
	}
	return a.controlCreateFingerprint(input)
}

func (a *App) controlFinalizeFingerprintCopy(profile *BrowserProfile, copyErr error) (*BrowserProfile, error) {
	if copyErr != nil {
		return profile, copyErr
	}
	if profile.CoreId == controlOfficialCoreID {
		a.browserMgr.Mutex.Lock()
		profile.FingerprintArgs = controlOfficialProfileArgs(profile.FingerprintArgs)
		err := a.browserMgr.SaveProfiles()
		a.browserMgr.Mutex.Unlock()
		return profile, err
	}
	seed, err := a.controlReserveSeed("", true)
	if err == nil {
		seed, err = a.controlReserveSeed(seed, false)
	}
	if err != nil {
		_ = a.browserMgr.Delete(profile.ProfileId)
		return nil, err
	}
	screenIndex, err := controlRandomIndex(len(controlFingerprintScreens))
	if err != nil {
		_ = a.browserMgr.Delete(profile.ProfileId)
		return nil, err
	}
	w, h := controlFingerprintScreens[screenIndex][0], controlFingerprintScreens[screenIndex][1]
	a.browserMgr.Mutex.Lock()
	profile.FingerprintArgs = controlSetArg(profile.FingerprintArgs, "--fingerprint", seed)
	profile.FingerprintArgs = controlSetArg(profile.FingerprintArgs, "--window-size", fmt.Sprintf("%d,%d", w, h))
	if profile.CoreId == controlFuryCoreID {
		profile.FingerprintArgs = controlFuryFingerprintArgs(profile.FingerprintArgs)
	}
	err = a.browserMgr.SaveProfiles()
	a.browserMgr.Mutex.Unlock()
	if err != nil {
		_ = a.browserMgr.Delete(profile.ProfileId)
		return nil, err
	}
	return profile, nil
}
