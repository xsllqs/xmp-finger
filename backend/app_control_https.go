package backend

import (
	"net"
	"net/url"
	"strings"
)

// Keep Chrome's native HTTPS upgrading and typed-domain HTTPS selection enabled.
// Explicit HTTP URLs and local development URLs remain valid browser targets.
func controlHTTPSArgs(args []string) []string {
	required := map[string]bool{"HttpsUpgrades": true, "OmniboxDefaultTypedNavigationsToHttps": true}
	result := []string{}
	enabled := []string{}
	disabled := []string{}
	for _, arg := range args {
		key, value, ok := strings.Cut(arg, "=")
		if ok && (key == "--enable-features" || key == "--disable-features") {
			for _, feature := range strings.Split(value, ",") {
				feature = strings.TrimSpace(feature)
				if feature == "" {
					continue
				}
				name := strings.SplitN(strings.SplitN(feature, "<", 2)[0], ":", 2)[0]
				if required[name] {
					continue
				}
				if key == "--enable-features" {
					enabled = append(enabled, feature)
				} else {
					disabled = append(disabled, feature)
				}
			}
		} else {
			result = append(result, arg)
		}
	}
	enabled = append(enabled, "HttpsUpgrades", "OmniboxDefaultTypedNavigationsToHttps")
	result = append(result, "--enable-features="+strings.Join(enabled, ","))
	if len(disabled) > 0 {
		result = append(result, "--disable-features="+strings.Join(disabled, ","))
	}
	return result
}

func controlDefaultHTTPS(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || strings.Contains(value, "://") || strings.HasPrefix(value, "about:") || strings.HasPrefix(value, "data:") || strings.HasPrefix(value, "javascript:") {
		return value
	}
	candidate := strings.TrimPrefix(value, "//")
	parsed, err := url.Parse("https://" + candidate)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || strings.ContainsAny(parsed.Host, " \t\r\n") {
		return value
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host) != nil {
		return "http://" + candidate
	}
	if !strings.Contains(host, ".") {
		return value
	}
	return "https://" + candidate
}
