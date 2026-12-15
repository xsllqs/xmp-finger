package backend

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Called before upstream managers are initialized. The two connection stacks
// remain separate: XMP managed profiles use only the built-in SOCKS5 bridge.
func (a *App) controlConfigureRuntimes() {
	if a.config == nil {
		return
	}
	a.controlMigrateSessionRestore()
	a.config.Browser.DefaultConnectorType = "native"
	a.config.Browser.ClashBinaryPath = ""
	// Update the original default id as well, so existing profiles keep their core binding.
	found := false
	for i := range a.config.Browser.Cores {
		core := &a.config.Browser.Cores[i]
		core.IsDefault = core.CoreId == "default"
		if core.CoreId == "default" {
			core.CoreName = "Chromium 150（本机可选）"
			core.CorePath = "chrome/bundled"
			found = true
		}
	}
	if !found {
		a.config.Browser.Cores = append(a.config.Browser.Cores, BrowserCore{CoreId: "default", CoreName: "Chromium（内置）", CorePath: "chrome/bundled", IsDefault: true})
	}
	if a.controlFuryAvailable() {
		furyFound := false
		for i := range a.config.Browser.Cores {
			core := &a.config.Browser.Cores[i]
			core.IsDefault = core.CoreId == controlFuryCoreID
			if core.CoreId == controlFuryCoreID {
				core.CorePath = a.controlBundledCorePath(controlFuryPath)
				core.CoreName = "Fury Chromium 158（内置）"
				furyFound = true
			}
		}
		if !furyFound {
			a.config.Browser.Cores = append(a.config.Browser.Cores, BrowserCore{CoreId: controlFuryCoreID, CoreName: "Fury Chromium 158（内置）", CorePath: a.controlBundledCorePath(controlFuryPath), IsDefault: true})
		}
	}
	if a.controlOfficialAvailable() {
		found := false
		for i := range a.config.Browser.Cores {
			core := &a.config.Browser.Cores[i]
			if !a.controlFuryAvailable() {
				core.IsDefault = core.CoreId == controlOfficialCoreID
			}
			if core.CoreId == controlOfficialCoreID {
				core.CorePath = controlOfficialPath
				core.CoreName = "Google Chrome 官方兼容模式"
				found = true
			}
		}
		if !found {
			a.config.Browser.Cores = append(a.config.Browser.Cores, BrowserCore{CoreId: controlOfficialCoreID, CoreName: "Google Chrome 官方兼容模式", CorePath: controlOfficialPath, IsDefault: !a.controlFuryAvailable()})
		}
	}
}

func (a *App) controlRegisterBundledCore() error {
	for _, p := range []string{controlNowhereRelativePath(runtime.GOOS)} {
		if info, err := os.Stat(a.controlBundledPath(p)); err != nil || info.IsDir() {
			return fmt.Errorf("客户端内置内核缺失：%s，请使用完整客户端包", p)
		}
	}
	fury := a.controlFuryAvailable()
	if runtime.GOOS == "darwin" && !fury {
		return fmt.Errorf("缺少 macOS ARM64 Fury 指纹内核，请使用完整客户端包")
	}
	if !fury && !a.controlOfficialAvailable() {
		if info, err := os.Stat(a.resolveAppPath("chrome/bundled/chrome.exe")); err != nil || info.IsDir() {
			return fmt.Errorf("缺少浏览器内核，请使用包含 Fury 158 的完整客户端包")
		}
	}
	if a.controlOfficialAvailable() && !fury {
		a.browserMgr.Mutex.Lock()
		changed := false
		for _, profile := range a.browserMgr.Profiles {
			if profile != nil && profile.CoreId == "" {
				profile.CoreId = "default"
				changed = true
			}
		}
		var err error
		if changed {
			err = a.browserMgr.SaveProfiles()
		}
		a.browserMgr.Mutex.Unlock()
		if err != nil {
			return err
		}
	}
	if err := a.browserMgr.SaveCore(BrowserCoreInput{CoreId: "default", CoreName: "Chromium 150（本机可选）", CorePath: "chrome/bundled", IsDefault: !fury && !a.controlOfficialAvailable()}); err != nil {
		return err
	}
	if a.controlFuryAvailable() {
		// Bind old implicit-default profiles to 150 before changing the default.
		// Opening a 158 profile with 150 later is not a safe rollback strategy.
		a.browserMgr.Mutex.Lock()
		changed := false
		for _, profile := range a.browserMgr.Profiles {
			if profile != nil && profile.CoreId == "" {
				profile.CoreId = "default"
				changed = true
			}
		}
		var saveErr error
		if changed {
			saveErr = a.browserMgr.SaveProfiles()
		}
		a.browserMgr.Mutex.Unlock()
		if saveErr != nil {
			return saveErr
		}
		if err := a.browserMgr.SaveCore(BrowserCoreInput{CoreId: controlFuryCoreID, CoreName: "Fury Chromium 158（内置）", CorePath: a.controlBundledCorePath(controlFuryPath), IsDefault: true}); err != nil {
			return err
		}
	}
	if a.controlOfficialAvailable() {
		if err := a.browserMgr.SaveCore(BrowserCoreInput{CoreId: controlOfficialCoreID, CoreName: "Google Chrome 官方兼容模式", CorePath: controlOfficialPath, IsDefault: !fury}); err != nil {
			return err
		}
	}
	if err := a.controlMigrateBookmarks(); err != nil {
		return err
	}
	return a.controlStoreProxies([]BrowserProxy{})
}

func (a *App) controlRequireProfileCore(id string) error {
	a.browserMgr.Mutex.Lock()
	profile := a.browserMgr.Profiles[id]
	legacy := profile != nil && (profile.CoreId == "default" || profile.CoreId == "")
	a.browserMgr.Mutex.Unlock()
	if legacy && runtime.GOOS == "darwin" {
		return fmt.Errorf("该实例尚未绑定 macOS Fury 内核，请备份数据后在实例设置中选择 Fury 158")
	}
	if legacy {
		path := "chrome/bundled"
		for _, core := range a.config.Browser.Cores {
			if core.CoreId == "default" && core.CorePath != "" {
				path = core.CorePath
				break
			}
		}
		if info, err := os.Stat(a.resolveAppPath(path + "/chrome.exe")); err != nil || info.IsDir() {
			return fmt.Errorf("该实例绑定 Chromium 150，离线包未包含此内核。请恢复原 150 内核文件，或备份实例数据后手动切换到 Fury 158")
		}
	}
	return nil
}

// Bypass the upstream normalizer, which automatically injects a direct node.
// This controlled pool contains only server-assigned entries, including zero.
func (a *App) controlStoreProxies(proxies []BrowserProxy) error {
	if a.browserMgr == nil || a.config == nil {
		return nil
	}
	a.browserMgr.Mutex.Lock()
	defer a.browserMgr.Mutex.Unlock()
	if a.browserMgr.ProxyDAO != nil {
		if err := a.browserMgr.ProxyDAO.ReplaceAll(proxies); err != nil {
			return err
		}
	}
	a.config.Browser.Proxies = append([]BrowserProxy{}, proxies...)
	// Fresh upstream profiles start as direct. Give only these unconfigured
	// profiles their first assigned node; existing explicit bindings are retained.
	changed := false
	if len(proxies) > 0 {
		for _, p := range a.browserMgr.Profiles {
			if p != nil && !p.Running && (p.ProxyId == "" || p.ProxyId == "__direct__") {
				p.ProxyId = proxies[0].ProxyId
				p.ProxyConfig = proxies[0].ProxyConfig
				p.ProxyMode = "fixed"
				changed = true
			}
		}
	}
	if changed {
		return a.browserMgr.SaveProfiles()
	}
	return nil
}

// Enable continuation once for existing installations; subsequent settings edits
// and per-profile disabled overrides remain authoritative.
func (a *App) controlMigrateSessionRestore() {
	marker := a.resolveAppPath("data/system/session-restore-v1.json")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		return
	}
	a.config.Browser.RestoreLastSession = true
	if err := a.config.Save(a.resolveAppPath("config.yaml")); err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return
	}
	_ = os.WriteFile(marker, []byte(`{"migrated":true}`), 0600)
}

// Change only this instance's bookmark bar preference while its browser is stopped.
func controlShowBookmarkBar(userDataDir string) error {
	if err := controlRemoveLegacyBarBookmarks(userDataDir); err != nil {
		return err
	}
	path := filepath.Join(userDataDir, "Default", "Preferences")
	prefs := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(raw, &prefs); err != nil {
			return fmt.Errorf("无法读取实例首选项：%w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if prefs == nil {
		return fmt.Errorf("实例首选项不是 JSON 对象")
	}
	bar := map[string]json.RawMessage{}
	if raw, ok := prefs["bookmark_bar"]; ok {
		if err = json.Unmarshal(raw, &bar); err != nil {
			return err
		}
		if bar == nil {
			return fmt.Errorf("实例书签栏首选项不是 JSON 对象")
		}
	}
	bar["show_on_all_tabs"] = json.RawMessage("true")
	prefs["bookmark_bar"], err = json.Marshal(bar)
	if err != nil {
		return err
	}
	content, err := json.Marshal(prefs)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ant-preferences-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err = file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func controlLegacyBookmark(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimPrefix(parsed.Hostname(), "www."))
	return host == "ping0.cc" || host == "iplark.com"
}
func (a *App) controlMigrateBookmarks() error {
	marker := a.resolveAppPath("data/system/bookmarks-destinations-v1.json")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		return nil
	}
	items := []BrowserBookmark{}
	for _, item := range a.BookmarkList() {
		if !controlLegacyBookmark(item.URL) {
			items = append(items, item)
		}
	}
	items = mergeBookmarksByURL(items, []BrowserBookmark{{Name: "Who 1ms 指纹检测", URL: "https://who.1ms.dog/zh-cn/"}, {Name: "IP Net Coffee", URL: "https://ip.net.coffee/ip/"}})
	if err := a.BookmarkSave(items); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(`{"migrated":true}`), 0600)
}
func controlRemoveLegacyBarBookmarks(userDataDir string) error {
	path := filepath.Join(userDataDir, "Default", "Bookmarks")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var root map[string]any
	if err = json.Unmarshal(raw, &root); err != nil {
		return err
	}
	roots, _ := root["roots"].(map[string]any)
	bar, _ := roots["bookmark_bar"].(map[string]any)
	changed := false
	var prune func(map[string]any)
	prune = func(folder map[string]any) {
		children, ok := folder["children"].([]any)
		if !ok {
			return
		}
		kept := make([]any, 0, len(children))
		for _, child := range children {
			node, ok := child.(map[string]any)
			if ok {
				value, _ := node["url"].(string)
				if controlLegacyBookmark(value) {
					changed = true
					continue
				}
				prune(node)
			}
			kept = append(kept, child)
		}
		folder["children"] = kept
	}
	prune(bar)
	if !changed {
		return nil
	}
	content, err := json.MarshalIndent(root, "", "   ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ant-bookmarks-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if _, err = file.Write(content); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (a *App) controlPauseProxyBridges(ids map[string]bool) {
	refs := []profileProxyBridgeRef{}
	a.bridgeMu.Lock()
	for id, ref := range a.profileBridgeRefs {
		if ids[ref.ProxyID] {
			refs = append(refs, ref)
			delete(a.profileBridgeRefs, id)
		}
	}
	a.bridgeMu.Unlock()
	for _, ref := range refs {
		a.releaseProxyBridgeRef(ref)
	}
}
