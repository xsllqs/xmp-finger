package backend

import (
	"fmt"
	"golang.org/x/net/http/httpproxy"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

// Update traffic uses a dedicated transport; it never changes instance transports.
func controlUpdateSystemProxy(request *http.Request) (*url.URL, error) {
	server, bypass, err := controlReadSystemProxy(request.URL.Scheme)
	if err != nil {
		return nil, err
	}
	if server == "" {
		return nil, nil
	}
	host := strings.ToLower(request.URL.Hostname())
	for _, rule := range bypass {
		rule = strings.ToLower(strings.TrimSpace(rule))
		if rule == "<local>" && !strings.Contains(host, ".") {
			return nil, nil
		}
		if matched, _ := path.Match(rule, host); matched {
			return nil, nil
		}
	}
	cfg := httpproxy.Config{HTTPProxy: server, HTTPSProxy: server, NoProxy: strings.Join(bypass, ",")}
	return cfg.ProxyFunc()(request.URL)
}
func controlUpdateNetworkClient(mode string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	switch strings.TrimSpace(mode) {
	case "", "system://":
		transport.Proxy = controlUpdateSystemProxy
	case "direct://":
		transport.Proxy = nil
	default:
		return nil, fmt.Errorf("请选择系统代理或直连下载")
	}
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("更新请求不允许重定向") }}, nil
}

var controlUpdateNetworkChoices sync.Map

func (a *App) controlUpdateNetworkMode() string {
	if value, ok := controlUpdateNetworkChoices.Load(a); ok {
		return value.(string)
	}
	return "system://"
}
