//go:build windows

package backend

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/sys/windows/registry"
)

func readControlSystemProxy(scheme string) (string, []string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return "", nil, nil
	}
	defer key.Close()
	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return "", nil, nil
	}
	raw, _, err := key.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(raw) == "" {
		return "", nil, fmt.Errorf("系统代理已启用，但未配置代理地址")
	}
	selected := strings.TrimSpace(raw)
	proxyScheme := "http"
	if strings.Contains(raw, "=") {
		values := map[string]string{}
		for _, entry := range strings.Split(raw, ";") {
			parts := strings.SplitN(entry, "=", 2)
			if len(parts) == 2 {
				values[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
			}
		}
		selected = values[scheme]
		if selected == "" {
			selected = values["http"]
		}
		if selected == "" {
			selected = values["socks"]
			proxyScheme = "socks5"
		}
	}
	if selected == "" {
		return "", nil, nil
	}
	if !strings.Contains(selected, "://") {
		selected = proxyScheme + "://" + selected
	}
	parsed, err := url.Parse(selected)
	if err != nil || parsed.Hostname() == "" || !(parsed.Scheme == "http" || parsed.Scheme == "https" || parsed.Scheme == "socks5") {
		return "", nil, fmt.Errorf("Windows 系统代理地址无效")
	}
	excluded, _, _ := key.GetStringValue("ProxyOverride")
	return parsed.String(), strings.Split(excluded, ";"), nil
}
