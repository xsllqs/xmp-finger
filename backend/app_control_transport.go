package backend

import (
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

// Only control-plane HTTPS uses the user's existing system proxy. Instance
// transports retain their explicit SOCKS5 dialers and never use this function.
var controlReadSystemProxy = readControlSystemProxy

func controlProxyForRequest(request *http.Request) (*url.URL, error) {
	environment := httpproxy.FromEnvironment()
	explicit := environment.HTTPProxy
	if request.URL.Scheme == "https" {
		explicit = environment.HTTPSProxy
	}
	if explicit != "" {
		return environment.ProxyFunc()(request.URL)
	}
	server, bypass, err := controlReadSystemProxy(request.URL.Scheme)
	if err != nil {
		return nil, err
	}
	if server == "" {
		return environment.ProxyFunc()(request.URL)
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
	if request.URL.Scheme == "https" {
		environment.HTTPSProxy = server
	} else {
		environment.HTTPProxy = server
	}
	// Preserve NO_PROXY and the standard loopback bypass, including local tests.
	environment.NoProxy = os.Getenv("NO_PROXY")
	if environment.NoProxy == "" {
		environment.NoProxy = os.Getenv("no_proxy")
	}
	return environment.ProxyFunc()(request.URL)
}

func newControlHTTPTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = controlProxyForRequest
	return transport
}
