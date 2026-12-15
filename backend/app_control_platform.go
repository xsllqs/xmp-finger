package backend

import (
	"path/filepath"
	"runtime"
	"strings"
)

func controlNowhereRelativePath(goos string) string {
	if goos == "windows" {
		return "bin/nowhere.exe"
	}
	return "bin/nowhere"
}
func controlFuryRelativeExecutable(goos string) string {
	if goos == "darwin" {
		return controlFuryPath + "/Fury.app/Contents/MacOS/Fury"
	}
	return controlFuryPath + "/chrome.exe"
}
func (a *App) controlBundledPath(relative string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(a.appRoot, filepath.FromSlash(relative))
	}
	return a.resolveAppPath(relative)
}
func (a *App) controlBundledCorePath(relative string) string {
	if runtime.GOOS == "darwin" {
		return a.controlBundledPath(relative)
	}
	return relative
}
func controlBundledFuryBinary(binary string) bool {
	normalized := strings.ToLower(filepath.ToSlash(filepath.Clean(binary)))
	return strings.Contains(normalized, "/fury158/") && strings.HasSuffix(normalized, "fury.app/contents/macos/fury")
}

func controlInitialProfileCore(goos string, furyAvailable bool) string {
	if goos == "darwin" && furyAvailable {
		return controlFuryCoreID
	}
	return ""
}
