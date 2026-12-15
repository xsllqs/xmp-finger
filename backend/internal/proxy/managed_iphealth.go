package proxy

import (
	"ant-chrome/backend/internal/config"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

var managedHealthClient = buildProbeHTTPClientContext
var managedHealthFallbacks = []string{"https://ipwho.is/", "https://ipinfo.io/json"}

// Every request, including fallback geolocation, uses the originally selected
// proxy and connector. A failed health source never falls back to host direct.
func fetchResilientIPHealth(proxyID string, proxies []config.BrowserProxy, xray *XrayManager, singbox *SingBoxManager, mihomo *ClashManager, mieru *MieruManager, connector string, cfg *IPHealthConfig) (map[string]interface{}, error) {
	if cfg == nil {
		cfg = &IPHealthConfig{}
	}
	target := strings.TrimSpace(cfg.URL)
	if target == "" {
		target = DefaultIPHealthURL
	}
	source := resolveIPHealthSource(cfg, target)
	parser := resolveIPHealthParser(cfg.Parser)
	meta := map[string]interface{}{"_source": source, "_targetUrl": target, "_parser": parser}
	src := resolveProxyConfig("", proxies, proxyID)
	if src == "" {
		return meta, fmt.Errorf("未找到代理配置")
	}
	budget := cfg.Timeout
	if budget <= 0 {
		budget = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	attempts := []map[string]interface{}{}
	primaryError := ""
	targets := []string{target}
	if strings.EqualFold(target, DefaultIPHealthURL) {
		targets = append(targets, managedHealthFallbacks...)
	}
	for index, endpoint := range targets {
		tries := 1
		if index == 0 {
			tries = 2
		}
		for attempt := 0; attempt < tries; attempt++ {
			if ctx.Err() != nil {
				break
			}
			// Keep time for independent sources; use a new connection and bridge lease
			// after a transport abort rather than reusing the failed local socket.
			perRequest := budget / time.Duration(len(targets)+1)
			if perRequest < time.Second {
				perRequest = time.Second
			}
			if perRequest > 5*time.Second {
				perRequest = 5 * time.Second
			}
			data, status, err := managedHealthRequest(ctx, src, proxyID, proxies, xray, singbox, mihomo, mieru, connector, endpoint, parser, perRequest)
			if err == nil {
				ip := mapString(data, "ip")
				if net.ParseIP(ip) == nil {
					err = fmt.Errorf("接口未返回有效出口 IP")
				}
			}
			if err == nil {
				if index > 0 {
					data = managedHealthGeo(endpoint, data)
					data["_partial"] = true
					data["_warning"] = "主健康服务不可用，仅获得出口 IP 与定位；风险评分和住宅/机房属性未知"
					data["_primaryError"] = primaryError
				}
				if _, ok := data["fraudScore"]; !ok {
					data["_partial"] = true
				}
				if _, ok := data["isResidential"]; !ok {
					data["_partial"] = true
				}
				if data["_partial"] == true && data["_warning"] == nil {
					data["_warning"] = "接口未提供完整风险评分与线路属性，仅展示已返回的信息"
				}
				data["_targetUrl"] = endpoint
				data["_parser"] = parser
				data["_attempts"] = attempts
				if index == 0 {
					data["_source"] = source
				} else if strings.Contains(endpoint, "ipwho.is") {
					data["_source"] = "ipwho.is"
				} else {
					data["_source"] = "ipinfo.io"
				}
				return data, nil
			}
			attempts = append(attempts, map[string]interface{}{"url": endpoint, "attempt": attempt + 1, "status": status, "error": err.Error()})
			if index == 0 {
				primaryError = err.Error()
			}
			// Auth/rate-limit/format errors do not improve by repeatedly hitting the
			// same service. A retry is only for transport aborts and server errors.
			if status != 0 && status < 500 {
				break
			}
			if attempt+1 < tries {
				select {
				case <-ctx.Done():
				case <-time.After(120 * time.Millisecond):
				}
			}
		}
	}
	meta["_attempts"] = attempts
	if primaryError == "" && ctx.Err() != nil {
		primaryError = ctx.Err().Error()
	}
	meta["error"] = primaryError
	return meta, fmt.Errorf("IP 健康检测暂不可用：所选代理上的主检测及备用定位均失败；%s", primaryError)
}

func managedHealthRequest(ctx context.Context, src, id string, proxies []config.BrowserProxy, xray *XrayManager, singbox *SingBoxManager, mihomo *ClashManager, mieru *MieruManager, connector, endpoint, parser string, timeout time.Duration) (map[string]interface{}, int, error) {
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, release, err := managedHealthClient(requestCtx, src, id, proxies, xray, singbox, mihomo, mieru, connector, timeout)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Close = true
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Ant-Browser-IPCheck/1.0")
	response, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if err != nil {
		return nil, 0, err
	}
	if len(body) > 1<<20 {
		return nil, response.StatusCode, fmt.Errorf("检测响应过大")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, response.StatusCode, fmt.Errorf("检测接口 HTTP %d", response.StatusCode)
	}
	data, err := parseIPHealthBody(body, parser)
	return data, response.StatusCode, err
}

func managedHealthGeo(endpoint string, data map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{"ip": mapString(data, "ip"), "country": mapString(data, "country"), "region": mapString(data, "region"), "city": mapString(data, "city"), "_providerData": data}
	if code := mapString(data, "country_code"); code != "" {
		result["country"] = code
	}
	result["asOrganization"] = mapString(data, "org")
	if connection, ok := data["connection"].(map[string]interface{}); ok {
		if org := mapString(connection, "org"); org != "" {
			result["asOrganization"] = org
		}
	}
	return result
}
