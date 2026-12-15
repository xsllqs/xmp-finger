package apppath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestXmpMacBundleKeepsRuntimeAndSeparatesWritableData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	app := filepath.Join(t.TempDir(), "XMP.app", "Contents", "MacOS")
	if err := os.MkdirAll(filepath.Join(app, "chrome"), 0755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(app, "config.yaml"), []byte("app: xmp"), 0644)
	if err := ensureWritableLayoutForOS(app, "darwin"); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, "Library", "Application Support", "xmp-ant-browser")
	if _, err := os.Stat(filepath.Join(state, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(state, "chrome")); !os.IsNotExist(err) {
		t.Fatal("copied signed runtime into user state")
	}
	if _, err := os.Stat(filepath.Join(app, "chrome")); err != nil {
		t.Fatal(err)
	}
}
