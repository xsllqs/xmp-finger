package proxy

import (
	"ant-chrome/backend/internal/config"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type managedHealthTestTransport func(*http.Request) (*http.Response, error)

func (f managedHealthTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestManagedIPHealthRetriesAndKeepsProxyOnFallback(t *testing.T) {
	old := managedHealthClient
	defer func() { managedHealthClient = old }()
	calls, releases, primary := 0, 0, 0
	managedHealthClient = func(_ context.Context, src, id string, _ []config.BrowserProxy, _ *XrayManager, _ *SingBoxManager, _ *ClashManager, _ *MieruManager, connector string, _ time.Duration) (*http.Client, func(), error) {
		if src != "socks5://127.0.0.1:12345" || id != "fixture" || connector != "mihomo" {
			t.Fatal("request escaped selected proxy", src, id, connector)
		}
		calls++
		return &http.Client{Transport: managedHealthTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == DefaultIPHealthURL {
				primary++
				return nil, fmt.Errorf("wsarecv: connection aborted fixture")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ip":"216.175.194.70","country_code":"US","region":"California","city":"Los Angeles","connection":{"org":"Fixture ISP"}}`)), Header: make(http.Header)}, nil
		})}, func() { releases++ }, nil
	}
	proxies := []config.BrowserProxy{{ProxyId: "fixture", ProxyConfig: "socks5://127.0.0.1:12345"}}
	data, err := fetchResilientIPHealth("fixture", proxies, nil, nil, nil, nil, "mihomo", nil)
	if err != nil || data["ip"] != "216.175.194.70" || data["country"] != "US" || data["_partial"] != true || data["_warning"] == nil {
		t.Fatal(data, err)
	}
	if _, ok := data["fraudScore"]; ok {
		t.Fatal("geolocation fabricated a fraud score")
	}
	if primary != 2 || calls != 3 || releases != 3 {
		t.Fatal("retry/lease lifecycle mismatch", primary, calls, releases)
	}
	// A custom target must not silently send requests to unrelated providers.
	before := calls
	data, err = fetchResilientIPHealth("fixture", proxies, nil, nil, nil, nil, "mihomo", &IPHealthConfig{URL: DefaultIPHealthURL + "/private", Timeout: time.Second})
	if err != nil || calls != before+1 {
		t.Fatal(data, err, calls)
	}
}
