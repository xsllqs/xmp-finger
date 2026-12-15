package backend

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Parse scutil output without executing a shell or changing the host proxy.
func controlParseMacSystemProxy(output, scheme string) (string, []string, error) {
	values := map[string]string{}
	bypass := []string{}
	inExceptions := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ExceptionsList :") {
			inExceptions = true
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if p := strings.SplitN(line, " : ", 2); len(p) == 2 {
				bypass = append(bypass, strings.TrimSpace(p[1]))
			}
			continue
		}
		if p := strings.SplitN(line, " : ", 2); len(p) == 2 {
			values[strings.TrimSpace(p[0])] = strings.TrimSpace(p[1])
		}
	}
	if values["ExcludeSimpleHostnames"] == "1" {
		bypass = append(bypass, "<local>")
	}
	choices := []string{"HTTP", "SOCKS"}
	if scheme == "https" {
		choices = []string{"HTTPS", "HTTP", "SOCKS"}
	}
	for _, kind := range choices {
		if values[kind+"Enable"] != "1" {
			continue
		}
		host := values[kind+"Proxy"]
		port, err := strconv.Atoi(values[kind+"Port"])
		if err != nil || port < 1 || port > 65535 || host == "" || strings.ContainsAny(host, "/@?# ") {
			return "", nil, fmt.Errorf("macOS 系统代理地址无效")
		}
		protocol := "http"
		if kind == "SOCKS" {
			protocol = "socks5"
		}
		u := url.URL{Scheme: protocol, Host: net.JoinHostPort(host, strconv.Itoa(port))}
		return u.String(), bypass, nil
	}
	if values["ProxyAutoConfigEnable"] == "1" || values["ProxyAutoDiscoveryEnable"] == "1" {
		return "", bypass, fmt.Errorf("当前系统代理为 PAC 自动配置，请配置手动系统代理或选择直连")
	}
	return "", bypass, nil
}
