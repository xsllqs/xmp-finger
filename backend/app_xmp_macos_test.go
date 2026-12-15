package backend

import (
	"strings"
	"testing"
)

func TestXmpMacPlatformRuntimePaths(t *testing.T) {
	if controlNowhereRelativePath("darwin") != "bin/nowhere" || controlNowhereRelativePath("windows") != "bin/nowhere.exe" {
		t.Fatal("wrong platform binary")
	}
	want := "chrome/bundled/fury158/Fury.app/Contents/MacOS/Fury"
	if controlFuryRelativeExecutable("darwin") != want || !controlFuryBinary("/Applications/XMP.app/Contents/MacOS/"+want) {
		t.Fatal("Mac Fury core not recognized")
	}
	if controlFuryBinary("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome") {
		t.Fatal("ordinary browser accepted as Fury")
	}
}
func TestXmpMacSystemProxyParsing(t *testing.T) {
	raw := `<dictionary> {
 HTTPEnable : 1
 HTTPProxy : 127.0.0.1
 HTTPPort : 7897
 HTTPSEnable : 1
 HTTPSProxy : 127.0.0.1
 HTTPSPort : 7898
 ExceptionsList : <array> {
  0 : *.local
  1 : 10.0.0.0/8
 }
 ExcludeSimpleHostnames : 1
}`
	url, bypass, err := controlParseMacSystemProxy(raw, "https")
	if err != nil || url != "http://127.0.0.1:7898" || len(bypass) != 3 {
		t.Fatal(url, bypass, err)
	}
	url, _, err = controlParseMacSystemProxy("SOCKSEnable : 1\nSOCKSProxy : ::1\nSOCKSPort : 1080", "https")
	if err != nil || url != "socks5://[::1]:1080" {
		t.Fatal(url, err)
	}
	url, _, err = controlParseMacSystemProxy("HTTPEnable : 0", "https")
	if err != nil || url != "" {
		t.Fatal(url, err)
	}
	_, _, err = controlParseMacSystemProxy("ProxyAutoConfigEnable : 1", "https")
	if err == nil || !strings.Contains(err.Error(), "PAC") {
		t.Fatal("PAC silently bypassed", err)
	}
	_, _, err = controlParseMacSystemProxy("HTTPEnable : 1\nHTTPProxy : user@server\nHTTPPort : 80", "http")
	if err == nil {
		t.Fatal("malformed proxy accepted")
	}
}

func TestXmpMacFreshDefaultUsesFury(t *testing.T) {
	if controlInitialProfileCore("darwin", true) != controlFuryCoreID || controlInitialProfileCore("windows", true) != "" || controlInitialProfileCore("darwin", false) != "" {
		t.Fatal("unsafe initial core selection")
	}
}
