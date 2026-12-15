package browser

import (
	"ant-chrome/backend/internal/config"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestXmpExistingAdvertisingBookmarksReorderWithoutReadding(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "Default")
	if err := os.MkdirAll(folder, 0755); err != nil {
		t.Fatal(err)
	}
	urls := []string{"https://www.google.com/", "https://mail.google.com/", "https://ads.google.com/aw/overview", "https://adsmanager.facebook.com/", "https://ads.tiktok.com/i18n/home/"}
	children := []interface{}{}
	defaults := []config.BrowserBookmark{}
	for _, u := range urls {
		children = append(children, map[string]interface{}{"type": "url", "url": u, "id": u, "name": "Custom " + u})
		defaults = append(defaults, config.BrowserBookmark{Name: u, URL: u})
	}
	children = append(children, map[string]interface{}{"type": "folder", "name": "My folder", "id": "folder-id", "children": []interface{}{}})
	root := newEmptyBookmarkRoot("1")
	root["roots"].(map[string]interface{})["bookmark_bar"].(map[string]interface{})["children"] = children
	data, _ := json.Marshal(root)
	p := filepath.Join(folder, "Bookmarks")
	if err := os.WriteFile(p, data, 0644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultBookmarks(dir, defaults); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(p)
	json.Unmarshal(data, &root)
	got := extractBarChildren(root)
	want := []string{urls[0], urls[4], urls[3], urls[2], urls[1]}
	for i, u := range want {
		node := got[i].(map[string]interface{})
		if node["url"] != u || node["id"] != u || node["name"] != "Custom "+u {
			t.Fatal("lost existing bookmark metadata", node)
		}
	}
	if len(got) != 6 || got[5].(map[string]interface{})["id"] != "folder-id" {
		t.Fatal("folder changed")
	}
	before := string(data)
	if err := EnsureDefaultBookmarks(dir, defaults); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(p)
	if before != string(after) {
		t.Fatal("not idempotent")
	}
}
