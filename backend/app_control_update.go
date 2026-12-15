package backend

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type controlUpdateRelease struct {
	Version string                               `json:"version"`
	URL     string                               `json:"url"`
	SHA256  string                               `json:"sha256"`
	Notes   string                               `json:"notes"`
	Assets  map[string]controlUpdateReleaseAsset `json:"assets,omitempty"`
}
type controlUpdateReleaseAsset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

const controlUpdateCDNOrigin = "https://xmp-download.mobml.com"

func controlTrustedCDNURL(endpoint *url.URL) bool {
	return endpoint != nil && endpoint.Scheme == "https" && endpoint.Host == "xmp-download.mobml.com" && endpoint.User == nil && endpoint.RawQuery == "" && endpoint.Fragment == "" && strings.HasPrefix(endpoint.Path, "/releases/") && !strings.Contains(endpoint.Path, "..") && strings.HasSuffix(endpoint.Path, ".zip")
}

func (a *App) controlCheckUpdate(channel, version string) AppUpdateInfo {
	return a.controlCheckUpdateWithNetwork(channel, version, a.controlUpdateNetworkMode())
}

func (a *App) controlCheckUpdateWithNetwork(channel, version, mode string) AppUpdateInfo {
	info := AppUpdateInfo{CurrentVersion: a.appVersion(), Assets: map[string]AppUpdateAsset{}}
	if strings.TrimSpace(mode) == "" {
		mode = a.controlUpdateNetworkMode()
	}
	client, err := controlUpdateNetworkClient(mode, 10*time.Second)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	controlUpdateNetworkChoices.Store(a, mode)
	defer client.CloseIdleConnections()
	if _, err := a.controlStatusWithClient(client); err != nil {
		info.Error = err.Error()
		return info
	}
	if normalizeUpdateChannel(channel) != UpdateChannelStable {
		info.Error = "管理版当前只提供正式更新通道"
		return info
	}
	var release controlUpdateRelease
	if err := a.controlRequestWithClient("client/update", nil, &release, client); err != nil {
		info.Error = err.Error()
		return info
	}
	if version != "" && normalizeUpdateVersion(version) != release.Version {
		info.Error = "所选管理版版本已不可用，请检查最新版本"
		return info
	}
	comparison, err := compareUpdateVersions(a.appVersion(), release.Version)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	base, err := controlURL()
	if err != nil {
		info.Error = err.Error()
		return info
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	if asset, ok := release.Assets[platform]; ok {
		release.URL = asset.URL
		release.SHA256 = asset.SHA256
	} else if platform != "windows-amd64" {
		info.Error = "当前平台尚未发布客户端安装包（" + platform + "），请等待对应版本发布"
		return info
	}
	endpoint, err := url.Parse(release.URL)
	if err != nil || !(strings.HasPrefix(release.URL, "/downloads/releases/") || controlTrustedCDNURL(endpoint)) || endpoint.RawQuery != "" || endpoint.Fragment != "" || strings.Contains(release.URL, "..") || !strings.HasSuffix(release.URL, ".zip") || len(release.SHA256) != 64 {
		info.Error = "更新清单无效"
		return info
	}
	for _, r := range release.SHA256 {
		if !strings.ContainsRune("0123456789abcdef", r) {
			info.Error = "更新校验值无效"
			return info
		}
	}
	info.OK = true
	info.LatestVersion = release.Version
	info.UpdateAvailable = comparison < 0
	info.ReleaseURL = base
	if base == "https://sockt.mobmili.com" {
		info.ReleaseURL = "https://ant.mobmili.com"
	}
	info.NotesURL = base
	info.Versions = []string{release.Version}
	assetURL := base + release.URL
	if controlTrustedCDNURL(endpoint) {
		assetURL = endpoint.String()
	}
	assetName := "Ant-Browser-Windows.zip"
	if platform == "darwin-arm64" {
		assetName = "Ant-Browser-macOS-arm64.zip"
	}
	info.Assets[platform] = AppUpdateAsset{Name: assetName, URL: assetURL, SHA256: release.SHA256}
	return info
}

func (a *App) controlUpdateAsset(version, key, channel string) (AppUpdateAsset, string, error) {
	return a.controlUpdateAssetWithNetwork(version, key, channel, a.controlUpdateNetworkMode())
}

func (a *App) controlUpdateAssetWithNetwork(version, key, channel, mode string) (AppUpdateAsset, string, error) {
	info := a.controlCheckUpdateWithNetwork(channel, version, mode)
	if !info.OK {
		return AppUpdateAsset{}, "", fmt.Errorf("%s", info.Error)
	}
	if !info.UpdateAvailable {
		return AppUpdateAsset{}, "", fmt.Errorf("当前已是最新版本")
	}
	if key == "" {
		key = updateAssetKey()
	}
	asset, ok := info.Assets[key]
	if !ok {
		return AppUpdateAsset{}, "", fmt.Errorf("管理版暂不支持此平台")
	}
	return asset, info.LatestVersion, nil
}

type controlUpdateTransport struct {
	base   http.RoundTripper
	origin string
	token  string
}

func (t controlUpdateTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if controlTrustedCDNURL(request.URL) {
		clone := request.Clone(request.Context())
		clone.Header = request.Header.Clone()
		clone.Header.Del("Authorization")
		clone.Header.Del("Cookie")
		clone.Header.Set("User-Agent", "Mozilla/5.0 XMP-Client-Updater")
		return t.base.RoundTrip(clone)
	}
	if request.URL.Scheme+"://"+request.URL.Host != t.origin || !strings.HasPrefix(request.URL.Path, "/downloads/releases/") {
		return nil, fmt.Errorf("拒绝向其他地址发送更新凭据")
	}
	clone := request.Clone(request.Context())
	clone.Header = request.Header.Clone()
	clone.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(clone)
}
func (t controlUpdateTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (a *App) controlUpdateHTTPClient(client *http.Client) (*http.Client, error) {
	base, err := controlURL()
	if err != nil {
		return nil, err
	}
	origin, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	value, ok := controlSessions.Load(a)
	if !ok {
		return nil, fmt.Errorf("请先登录后下载更新")
	}
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	result := *client
	result.Transport = controlUpdateTransport{transport, origin.Scheme + "://" + origin.Host, value.(*controlSession).token}
	result.CheckRedirect = func(*http.Request, []*http.Request) error { return fmt.Errorf("更新下载不允许重定向") }
	return &result, nil
}

func (a *App) controlDownloadUpdate(version, key, proxyConfig, proxyID, channel string) error {
	if strings.TrimSpace(proxyConfig) == "" {
		proxyConfig = a.controlUpdateNetworkMode()
	}
	asset, version, err := a.controlUpdateAssetWithNetwork(version, key, channel, proxyConfig)
	if err != nil {
		return err
	}
	client, err := controlUpdateNetworkClient(proxyConfig, updateDownloadTimeout)
	if err != nil {
		return err
	}
	client, err = a.controlUpdateHTTPClient(client)
	if err != nil {
		return err
	}
	return a.startBackgroundTask(func(ctx context.Context) {
		emit := func(phase string, progress int, message string) { a.emitUpdateProgress(ctx, phase, progress, message) }
		defer client.CloseIdleConnections()
		if err := a.downloadUpdatePackage(ctx, version, asset, client, emit); err != nil {
			emit("error", 0, err.Error())
		}
	})
}

func controlUpdateVersionPath(version string) bool {
	if version == "" || filepath.Base(version) != version || strings.ContainsAny(version, "/\\:") {
		return false
	}
	_, err := parseUpdateVersion(version)
	return err == nil
}

func (a *App) controlStartUpdateChecks() {
	if a == nil || a.config == nil || !a.config.Update.ShouldAutoCheck() {
		return
	}
	_ = a.startBackgroundTask(func(ctx context.Context) {
		timer := time.NewTimer(2 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			// Do not check before the user explicitly chooses a network and starts a check.
			_, selected := controlUpdateNetworkChoices.Load(a)
			if _, loggedIn := controlSessions.Load(a); loggedIn && selected {
				info := a.controlCheckUpdate(UpdateChannelStable, "")
				if info.OK && info.UpdateAvailable {
					a.emitRuntimeEventWithContext(ctx, "app:update:available", info)
				}
			}
			timer.Reset(time.Hour)
		}
	})
}
