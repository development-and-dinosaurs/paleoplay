package internal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMergeAndroidUsageDirIdempotentAndPreservesExisting(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	usageDir := filepath.Join(tmp, "usage")
	gamesDir := GamesDir
	playtimePath := filepath.Join(tmp, "android-playtime.json")
	if err := os.MkdirAll(usageDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gamesDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Pre-existing Takeout data for an earlier date + overlapping date.
	existingPT := AndroidPlaytimeStore{
		ByGame: map[string]AndroidPlaytimeGame{
			"pokemon-tcg-pocket": {
				Name:        "Pokémon TCG Pocket",
				PackageName: "jp.pokemon.pokemontcgp",
				Minutes:     50,
				Days:        2,
				FirstPlayed: "2026-12-10",
				LastPlayed:  "2026-12-12",
			},
		},
		Daily: map[string]map[string]int{
			"2026-12-10": {"pokemon-tcg-pocket": 30},
			"2026-12-12": {"pokemon-tcg-pocket": 20},
		},
	}
	if err := writeJSONFile(playtimePath, existingPT); err != nil {
		t.Fatal(err)
	}

	// Pre-existing canonical game file + a hidden game file.
	if err := writeJSONFile(filepath.Join(gamesDir, "pokemon-tcg-pocket.json"), GameFile{
		Slug:      "pokemon-tcg-pocket",
		Name:      "Pokémon TCG Pocket",
		Platforms: []string{"Android"},
		IDs:       GameIDs{Android: "jp.pokemon.pokemontcgp"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(gamesDir, "hidden-game.json"), GameFile{
		Slug:   "hidden-game",
		Name:   "Hidden Game",
		Hidden: true,
		IDs:    GameIDs{Android: "com.example.hidden"},
	}); err != nil {
		t.Fatal(err)
	}

	// Write two daily usage export files.
	day1 := DailyUsageExport{
		SchemaVersion: 1,
		Date:          "2026-12-12",
		Timezone:      "Europe/London",
		ExportedAt:    "2026-12-13T01:00:00Z",
		Games: []GameUsageEntry{
			{PackageName: "jp.pokemon.pokemontcgp", AppName: "Pokémon TCG Pocket", Minutes: 35, ForegroundMs: 2100000},
			{PackageName: "com.example.hidden", AppName: "Hidden Game", Minutes: 15, ForegroundMs: 900000},
			{PackageName: "com.example.ignored", AppName: "Ignored App", Minutes: 10, ForegroundMs: 600000},
		},
	}
	day2 := DailyUsageExport{
		SchemaVersion: 1,
		Date:          "2026-12-13",
		Timezone:      "Europe/London",
		ExportedAt:    "2026-12-14T01:00:00Z",
		Games: []GameUsageEntry{
			{PackageName: "jp.pokemon.pokemontcgp", AppName: "Pokémon TCG Pocket", Minutes: 25, ForegroundMs: 1500000},
			{PackageName: "com.sideload.indie", AppName: "Sideloaded Indie", Minutes: 40, ForegroundMs: 2400000},
		},
	}
	if err := writeJSONFile(filepath.Join(usageDir, "usage-2026-12-12.json"), day1); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(usageDir, "usage-2026-12-13.json"), day2); err != nil {
		t.Fatal(err)
	}

	overrides := map[string]string{
		"com.example.ignored": "ignore",
		"com.sideload.indie":  "Sideloaded Indie",
	}

	// Run twice to verify idempotency.
	for i := 0; i < 2; i++ {
		days, touched, err := MergeAndroidUsageDir(usageDir, overrides, playtimePath, gamesDir)
		if err != nil {
			t.Fatalf("run %d: unexpected err: %v", i, err)
		}
		if days != 2 || touched != 2 {
			t.Fatalf("run %d: got days=%d touched=%d, want 2, 2", i, days, touched)
		}
	}

	store, err := LoadAndroidPlaytimeStore(playtimePath)
	if err != nil {
		t.Fatal(err)
	}

	// 2026-12-10 (30) + 2026-12-12 (max(20, 35) = 35) + 2026-12-13 (25) = 90m over 3 days.
	tcg := store.ByGame["pokemon-tcg-pocket"]
	if tcg.Minutes != 90 || tcg.Days != 3 || tcg.FirstPlayed != "2026-12-10" || tcg.LastPlayed != "2026-12-13" {
		t.Fatalf("unexpected pokemon-tcg-pocket summary: %+v", tcg)
	}

	// Sideloaded game added cleanly.
	indie := store.ByGame["sideloaded-indie"]
	if indie.Minutes != 40 || indie.Days != 1 || indie.PackageName != "com.sideload.indie" {
		t.Fatalf("unexpected sideloaded-indie summary: %+v", indie)
	}

	// Hidden and ignored apps must not appear.
	if _, ok := store.ByGame["hidden-game"]; ok {
		t.Fatalf("hidden-game should not be added to android-playtime.json")
	}
	if _, ok := store.ByGame["ignored-app"]; ok {
		t.Fatalf("ignored-app should not be added to android-playtime.json")
	}

	// Verify data/games/pokemon-tcg-pocket.json was updated with 90m and lastPlayed=2026-12-13.
	raw, err := os.ReadFile(filepath.Join(gamesDir, "pokemon-tcg-pocket.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gf GameFile
	if err := json.Unmarshal(raw, &gf); err != nil {
		t.Fatal(err)
	}
	if gf.Playtime == nil || gf.Playtime.Minutes != 90 || gf.LastPlayed != "2026-12-13" {
		t.Fatalf("unexpected updated game file: playtime=%+v lastPlayed=%q", gf.Playtime, gf.LastPlayed)
	}
}

func TestMergeAndroidUsageDirSumsAcrossDevices(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	usageDir := filepath.Join(tmp, "usage")
	playtimePath := filepath.Join(tmp, "android-playtime.json")
	if err := os.MkdirAll(usageDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(GamesDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(GamesDir, "pokemon-tcg-pocket.json"), GameFile{
		Slug:      "pokemon-tcg-pocket",
		Name:      "Pokémon TCG Pocket",
		Platforms: []string{"Android"},
		IDs:       GameIDs{Android: "jp.pokemon.pokemontcgp"},
	}); err != nil {
		t.Fatal(err)
	}

	// Legacy v0.4.1 un-tagged file (should be ignored once device-tagged files exist for the same date).
	legacy := DailyUsageExport{
		SchemaVersion: 1,
		Date:          "2026-12-13",
		ExportedAt:    "2026-12-14T00:00:00Z",
		Games: []GameUsageEntry{
			{PackageName: "jp.pokemon.pokemontcgp", AppName: "Pokémon TCG Pocket", Minutes: 20},
		},
	}
	// Device 1 + Device 2 both playing the same game on 2026-12-13.
	dev1 := DailyUsageExport{
		SchemaVersion: 1,
		Date:          "2026-12-13",
		DeviceID:      "pixel-9-pro-xl",
		ExportedAt:    "2026-12-14T01:00:00Z",
		Games: []GameUsageEntry{
			{PackageName: "jp.pokemon.pokemontcgp", AppName: "Pokémon TCG Pocket", Minutes: 20},
		},
	}
	dev2 := DailyUsageExport{
		SchemaVersion: 1,
		Date:          "2026-12-13",
		DeviceID:      "galaxy-tab-s9",
		ExportedAt:    "2026-12-14T01:05:00Z",
		Games: []GameUsageEntry{
			{PackageName: "jp.pokemon.pokemontcgp", AppName: "Pokémon TCG Pocket", Minutes: 35},
		},
	}
	if err := writeJSONFile(filepath.Join(usageDir, "usage-2026-12-13.json"), legacy); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(usageDir, "usage-2026-12-13-pixel-9-pro-xl.json"), dev1); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(filepath.Join(usageDir, "usage-2026-12-13-galaxy-tab-s9.json"), dev2); err != nil {
		t.Fatal(err)
	}

	// Run twice to verify idempotency (20 + 35 = 55m, NOT 75m and NOT 110m).
	for i := 0; i < 2; i++ {
		if _, _, err := MergeAndroidUsageDir(usageDir, nil, playtimePath, GamesDir); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}

	store, err := LoadAndroidPlaytimeStore(playtimePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Daily["2026-12-13"]["pokemon-tcg-pocket"]; got != 55 {
		t.Fatalf("daily minutes = %d, want 55 (20+35, ignoring legacy)", got)
	}
}
