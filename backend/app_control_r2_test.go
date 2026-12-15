package backend

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type r2TestTransport func(*http.Request) (*http.Response, error)

func (f r2TestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestXmpR2DownloadTrustAndCredentialIsolation(t *testing.T) {
	hits := 0
	tr := controlUpdateTransport{base: r2TestTransport(func(r *http.Request) (*http.Response, error) {
		hits++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("credentials leaked to CDN")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("zip")), Header: make(http.Header)}, nil
	}), origin: "https://xmp.mobml.com", token: "secret"}
	req, _ := http.NewRequest("GET", "https://xmp-download.mobml.com/releases/Ant-Browser-2026.12.15.3.zip", nil)
	req.Header.Set("Authorization", "secret")
	req.Header.Set("Cookie", "session=secret")
	r, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if req.Header.Get("Authorization") != "secret" {
		t.Fatal("request mutated")
	}
	for _, raw := range []string{"https://evil.example/releases/a.zip", "http://xmp-download.mobml.com/releases/a.zip", "https://xmp-download.mobml.com.evil.example/releases/a.zip", "https://xmp-download.mobml.com/releases/a.zip?token=bad", "https://user@xmp-download.mobml.com/releases/a.zip"} {
		u, _ := url.Parse(raw)
		if controlTrustedCDNURL(u) {
			t.Fatalf("trusted unsafe URL %s", raw)
		}
		req, _ := http.NewRequest("GET", raw, nil)
		if _, err := tr.RoundTrip(req); err == nil {
			t.Fatalf("allowed unsafe URL %s", raw)
		}
	}
	if hits != 1 {
		t.Fatal(hits)
	}
}
