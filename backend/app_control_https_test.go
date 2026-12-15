package backend

import (
	"strings"
	"testing"
)

func TestControlHTTPSDefaults(t *testing.T) {
	cases := map[string]string{"example.com/path?a=1": "https://example.com/path?a=1", "//example.com": "https://example.com", "http://example.com": "http://example.com", "https://example.com": "https://example.com", "127.0.0.1:8765": "http://127.0.0.1:8765", "localhost:8765": "http://localhost:8765", "about:blank": "about:blank", "chrome://newtab/": "chrome://newtab/", "file:///D:/test.html": "file:///D:/test.html", "data:text/html,Hello": "data:text/html,Hello"}
	for input, want := range cases {
		if got := controlDefaultHTTPS(input); got != want {
			t.Fatalf("%q -> %q want %q", input, got, want)
		}
	}
	got := controlHTTPSArgs([]string{"--enable-features=OtherFeature", "--disable-features=HttpsUpgrades,CanvasOopRasterization", "--proxy-server=http://127.0.0.1:1234"})
	text := strings.Join(got, " ")
	if !strings.Contains(text, "--enable-features=OtherFeature,HttpsUpgrades,OmniboxDefaultTypedNavigationsToHttps") || !strings.Contains(text, "--disable-features=CanvasOopRasterization") || !strings.Contains(text, "--proxy-server=http://127.0.0.1:1234") {
		t.Fatal(got)
	}
	if strings.Join(controlHTTPSArgs(got), " ") != text {
		t.Fatal("HTTPS argument merge is not idempotent")
	}
}
