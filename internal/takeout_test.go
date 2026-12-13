package internal

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func createTestTakeoutZip(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFindLatestAndParseTakeoutZip(t *testing.T) {
	tmp := t.TempDir()

	// Unrelated/browser-only zip (should be skipped)
	createTestTakeoutZip(t, filepath.Join(tmp, "takeout-20261213T115325Z-001.zip"), map[string]string{
		"Takeout/archive_browser.html": "<html></html>",
	})

	// Actual Play Games zip
	playGamesZip := filepath.Join(tmp, "takeout-20261213T115325Z-1-001.zip")
	createTestTakeoutZip(t, playGamesZip, map[string]string{
		takeoutPlaytimeEntry: `{"daily_playtimes":[
			{"user_date":{"year":2026,"month":12,"day":12},"fragments":[
				{"package_name":"com.tencent.mhadv","play_duration":{"seconds":3600}},
				{"package_name":"com.nianticlabs.monsterhunter","play_duration":{"seconds":1800}}
			]}
		]}`,
		takeoutGamesPrefix + "Eden_ The Game/Achievements.json": `{"achievements":[
			{"name":"Lumberjack","state":"UNLOCKED","last_updated_timestamp_millis":1700000000000},
			{"name":"Locked One","state":"REVEALED","last_updated_timestamp_millis":0}
		]}`,
	})

	found, err := FindLatestTakeoutZip(tmp)
	if err != nil {
		t.Fatalf("FindLatestTakeoutZip error: %v", err)
	}
	if found != playGamesZip {
		t.Fatalf("found = %q, want %q", found, playGamesZip)
	}

	parsed, err := ParseTakeoutZip(found)
	if err != nil {
		t.Fatalf("ParseTakeoutZip error: %v", err)
	}
	if len(parsed.Playtime) != 2 {
		t.Fatalf("len(Playtime) = %d, want 2", len(parsed.Playtime))
	}
	if len(parsed.Achievements["Eden_ The Game"]) != 1 || parsed.Achievements["Eden_ The Game"][0].Name != "Lumberjack" {
		t.Fatalf("unexpected Achievements: %+v", parsed.Achievements)
	}

	ptOut := filepath.Join(tmp, "data", "android-playtime.json")
	achOut := filepath.Join(tmp, "data", "android-achievements.json")
	overrides := map[string]string{
		"com.tencent.mhadv":             "Monster Hunter Outlanders",
		"com.nianticlabs.monsterhunter": "Monster Hunter Now",
	}
	InitIGDB("", "")
	ptN, achN, _, err := BuildAndroidTakeoutOutputs(parsed, overrides, ptOut, achOut, false, 0)
	if err != nil {
		t.Fatalf("BuildAndroidTakeoutOutputs error: %v", err)
	}
	if ptN != 2 || achN != 1 {
		t.Fatalf("counts = (%d, %d), want (2, 1)", ptN, achN)
	}

	raw, err := os.ReadFile(ptOut)
	if err != nil {
		t.Fatal(err)
	}
	var store AndroidPlaytimeStore
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatal(err)
	}
	mho := store.ByGame["monster-hunter-outlanders"]
	if mho.Minutes != 60 || mho.Days != 1 || store.Daily["2026-12-12"]["monster-hunter-outlanders"] != 60 {
		t.Fatalf("unexpected MHO store entry: %+v, daily=%+v", mho, store.Daily)
	}
}
