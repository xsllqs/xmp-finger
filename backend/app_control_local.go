package backend

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type LocalSocks5Input struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func localSocks5Proxy(input LocalSocks5Input) (BrowserProxy, error) {
	host := strings.TrimSpace(input.Host)
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if host == "" || strings.ContainsAny(host, " /\\@?#\r\n\t") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) || input.Port < 1 || input.Port > 65535 {
		return BrowserProxy{}, fmt.Errorf("请输入有效的主机/IP 和 1–65535 端口")
	}
	if net.ParseIP(host) == nil {
		if len(host) > 253 {
			return BrowserProxy{}, fmt.Errorf("代理主机名过长")
		}
		for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return BrowserProxy{}, fmt.Errorf("代理主机名无效")
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
					return BrowserProxy{}, fmt.Errorf("代理主机名须为 IP 或有效 DNS 名称")
				}
			}
		}
	}
	if len(input.Username) > 255 || len(input.Password) > 255 || (input.Username == "") != (input.Password == "") {
		return BrowserProxy{}, fmt.Errorf("SOCKS5 用户名和密码须同时填写，且各不超过 255 字节")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len(name) > 200 {
		return BrowserProxy{}, fmt.Errorf("请填写代理名称（不超过 200 字节）")
	}
	u := &url.URL{Scheme: "socks5", Host: net.JoinHostPort(host, strconv.Itoa(input.Port))}
	if input.Username != "" {
		u.User = url.UserPassword(input.Username, input.Password)
	}
	return BrowserProxy{ProxyId: input.ID, ProxyName: name, ProxyConfig: u.String(), GroupName: "手动 SOCKS5", PreferredKernel: "native"}, nil
}

func (a *App) controlLoadLocalProxies(s *controlSession, username string) error {
	base, _ := controlURL()
	key := sha256.Sum256([]byte(base + "\x00" + username))
	s.localPath = a.resolveAppPath(fmt.Sprintf("data/local-socks5/%x.json", key))
	data, err := os.ReadFile(s.localPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var entries []LocalSocks5Input
	if err = json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("手动代理配置损坏：%w", err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.ID, "ant-local-") || seen[entry.ID] {
			return fmt.Errorf("手动代理 ID 无效")
		}
		p, e := localSocks5Proxy(entry)
		if e != nil {
			return e
		}
		seen[entry.ID] = true
		s.locals = append(s.locals, p)
	}
	return nil
}

func localSocks5Entries(proxies []BrowserProxy) []LocalSocks5Input {
	result := []LocalSocks5Input{}
	for _, p := range proxies {
		u, err := url.Parse(p.ProxyConfig)
		if err != nil {
			continue
		}
		port, _ := strconv.Atoi(u.Port())
		entry := LocalSocks5Input{ID: p.ProxyId, Name: p.ProxyName, Host: u.Hostname(), Port: port}
		if u.User != nil {
			entry.Username = u.User.Username()
			entry.Password, _ = u.User.Password()
		}
		result = append(result, entry)
	}
	return result
}

func (a *App) controlSaveLocals(s *controlSession, proxies []BrowserProxy) error {
	data, err := json.MarshalIndent(localSocks5Entries(proxies), "", "  ")
	if err != nil {
		return err
	}
	if s.localPath == "" {
		return fmt.Errorf("手动代理存储未初始化")
	}
	if err = os.MkdirAll(filepath.Dir(s.localPath), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(s.localPath), ".socks5-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, s.localPath); err != nil {
		return err
	}
	// The control lock serializes changes and periodic backend synchronization.
	s.mu.RLock()
	merged := append(append([]BrowserProxy{}, s.proxies...), proxies...)
	s.mu.RUnlock()
	if err = a.controlStoreProxies(merged); err != nil {
		return err
	}
	s.mu.Lock()
	s.locals = proxies
	s.mu.Unlock()
	a.emitRuntimeEvent("control:proxies", len(merged))
	return nil
}

func (a *App) ControlSaveLocalSocks5(input LocalSocks5Input) error {
	if _, err := a.ControlStatus(); err != nil {
		return err
	}
	controlSyncMu.Lock()
	defer controlSyncMu.Unlock()
	value, ok := controlSessions.Load(a)
	if !ok {
		return fmt.Errorf("请先登录")
	}
	s := value.(*controlSession)
	s.mu.RLock()
	locals := append([]BrowserProxy{}, s.locals...)
	s.mu.RUnlock()
	index := -1
	if input.ID == "" {
		input.ID = "ant-local-" + generateUUID()
	} else {
		for i, p := range locals {
			if p.ProxyId == input.ID {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("只能编辑当前账号的手动代理")
		}
	}
	p, err := localSocks5Proxy(input)
	if err != nil {
		return err
	}
	if index < 0 {
		locals = append(locals, p)
	} else {
		locals[index] = p
	}
	return a.controlSaveLocals(s, locals)
}

func (a *App) ControlDeleteLocalSocks5(id string) error {
	if _, err := a.ControlStatus(); err != nil {
		return err
	}
	controlSyncMu.Lock()
	defer controlSyncMu.Unlock()
	value, ok := controlSessions.Load(a)
	if !ok {
		return fmt.Errorf("请先登录")
	}
	s := value.(*controlSession)
	s.mu.RLock()
	locals := append([]BrowserProxy{}, s.locals...)
	s.mu.RUnlock()
	for i, p := range locals {
		if p.ProxyId == id {
			return a.controlSaveLocals(s, append(locals[:i], locals[i+1:]...))
		}
	}
	return fmt.Errorf("只能删除当前账号的手动代理")
}
