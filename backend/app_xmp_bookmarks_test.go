package backend

import (
	"reflect"
	"testing"
)

func TestXmpAdvertisingBookmarkMigrationPreservesCustomAndIsOneTime(t *testing.T) {
	custom := BrowserBookmark{Name: "Custom", URL: "https://example.com/", OpenOnStart: true}
	input := []BrowserBookmark{custom, {Name: "Claude", URL: "https://claude.ai/"}, {Name: "GPT", URL: "https://chatgpt.com/"}, {Name: "Video", URL: "https://www.youtube.com/"}, {Name: "My Facebook", URL: "https://adsmanager.facebook.com/", OpenOnStart: true}}
	got, changed := migrateXmpAdvertisingBookmarks(input)
	if !changed {
		t.Fatal("not migrated")
	}
	if got[0] != custom {
		t.Fatal("custom bookmark changed")
	}
	seen := map[string]int{}
	for _, b := range got {
		seen[b.URL]++
	}
	for _, u := range []string{"https://ads.tiktok.com/i18n/home/", "https://adsmanager.facebook.com/", "https://ads.google.com/aw/overview"} {
		if seen[u] != 1 {
			t.Fatal(u, seen)
		}
	}
	if len(got) != 4 || !got[1].OpenOnStart || got[1].Name != "My Facebook" {
		t.Fatalf("lost preferences: %#v", got)
	}
	twice, changed := migrateXmpAdvertisingBookmarks(got)
	if changed || !reflect.DeepEqual(twice, got) {
		t.Fatal("migration not idempotent")
	}
	edited := []BrowserBookmark{custom}
	after, changed := migrateXmpAdvertisingBookmarks(edited)
	if changed || !reflect.DeepEqual(after, edited) {
		t.Fatal("repopulated user-edited bookmarks")
	}
}

func TestXmpAdvertisingBookmarksFollowGoogleAndPreserveSettings(t *testing.T) {
	google := BrowserBookmark{Name: "Google", URL: "https://www.google.com/"}
	gmail := BrowserBookmark{Name: "Gmail", URL: "https://mail.google.com/", OpenOnStart: true}
	fb := advertisingBookmarkList[1]
	fb.Name = "My Facebook"
	fb.OpenOnStart = true
	input := []BrowserBookmark{defaultBookmarkList[0], google, gmail, fb, advertisingBookmarkList[2], advertisingBookmarkList[0]}
	got, changed := migrateXmpAdvertisingBookmarks(input)
	want := []BrowserBookmark{input[0], google, advertisingBookmarkList[0], fb, advertisingBookmarkList[2], gmail}
	if !changed || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected order %#v", got)
	}
	twice, changed := migrateXmpAdvertisingBookmarks(got)
	if changed || !reflect.DeepEqual(twice, want) {
		t.Fatal("order is not stable")
	}
	if !reflect.DeepEqual(defaultBookmarkList[2:5], advertisingBookmarkList) {
		t.Fatal("fresh defaults have wrong order")
	}
}
