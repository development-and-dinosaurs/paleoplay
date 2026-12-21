package internal

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	tmp := chdirTemp(t) // BuildAndroidTakeoutOutputs writes game files under GamesDir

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

func TestMergeAndroidTakeoutDeduplicatesByIGDBAndAndroidID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Write([]byte(`{"access_token":"tok","expires_in":3600}`))
		case "/games":
			w.Write([]byte(`[{"id":288324,"name":"Pokémon Trading Card Game Pocket","slug":"pokemon-trading-card-game-pocket"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origToken := twitchTokenURL
	origGames := igdbGamesURL
	twitchTokenURL = srv.URL + "/token"
	igdbGamesURL = srv.URL + "/games"
	InitIGDB("cid", "csec")
	defer func() {
		twitchTokenURL = origToken
		igdbGamesURL = origGames
		InitIGDB("", "")
	}()

	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	// Existing canonical game with IGDB 288324 and Android package ID.
	if err := WriteGameFile(GameFile{
		Slug:        "pok-mon-trading-card-game-pocket",
		Name:        "Pokémon Trading Card Game Pocket",
		Platforms:   []string{"Android"},
		IDs:         GameIDs{IGDB: "288324", Android: "jp.pokemon.pokemontcgp"},
		FirstPlayed: "2024-10-30",
		LastPlayed:  "2024-12-09",
		Playtime:    &GamePlaytime{Minutes: 470, ByPlatform: map[string]int{"Android": 470}},
	}); err != nil {
		t.Fatal(err)
	}

	// Takeout achievements arrive under alternate display title "Pokémon TCG Pocket" (different slug).
	achStore := map[string]AndroidGameAchievements{
		"pok-mon-tcg-pocket": {
			Name: "Pokémon TCG Pocket",
			Unlocked: []TakeoutUnlockedAchievement{
				{Name: "Raise your player level", UnlockTime: 1797149582},
			},
		},
	}

	updated, err := MergeAndroidTakeoutIntoGames(GamesDir, AndroidPlaytimeStore{}, achStore)
	if err != nil {
		t.Fatalf("MergeAndroidTakeoutIntoGames error: %v", err)
	}
	if updated != 1 {
		t.Fatalf("updated = %d, want 1", updated)
	}

	// Must NOT have created duplicate pok-mon-tcg-pocket.json.
	if _, err := os.Stat(filepath.Join(GamesDir, "pok-mon-tcg-pocket.json")); !os.IsNotExist(err) {
		t.Fatalf("expected duplicate pok-mon-tcg-pocket.json NOT to be created")
	}

	// Canonical file must now have the merged achievement.
	canon, err := ReadGameFile(filepath.Join(GamesDir, "pok-mon-trading-card-game-pocket.json"))
	if err != nil {
		t.Fatal(err)
	}
	if canon.Achievements == nil || canon.Achievements.UnlockedCount != 1 {
		t.Fatalf("expected 1 merged achievement in canonical file, got %+v", canon.Achievements)
	}
}

func TestBuildAndroidTakeoutOutputsUsesExistingAndroidID(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	if err := WriteGameFile(GameFile{
		Slug:      "monster-hunter-now",
		Name:      "Monster Hunter Now",
		Platforms: []string{"Android"},
		IDs:       GameIDs{IGDB: "247545", Android: "com.nianticlabs.monsterhunter"},
	}); err != nil {
		t.Fatal(err)
	}

	// Even if IGDB would have mis-matched this package to Monster Hunter 3 Ultimate,
	// BuildAndroidTakeoutOutputs must use the already-linked game file.
	parsed := TakeoutData{
		Playtime: []TakeoutPlaytimeFragment{
			{Date: "2026-05-04", PackageName: "com.nianticlabs.monsterhunter", Seconds: 3600},
		},
		Achievements: map[string][]TakeoutUnlockedAchievement{},
	}
	ptOut := filepath.Join(tmp, "data", "android-playtime.json")
	achOut := filepath.Join(tmp, "data", "android-achievements.json")
	InitIGDB("", "")

	ptN, _, _, err := BuildAndroidTakeoutOutputs(parsed, nil, ptOut, achOut, false, 0)
	if err != nil {
		t.Fatalf("BuildAndroidTakeoutOutputs error: %v", err)
	}
	if ptN != 1 {
		t.Fatalf("ptN = %d, want 1", ptN)
	}
	store, err := LoadAndroidPlaytimeStore(ptOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.ByGame["monster-hunter-now"]; !ok {
		t.Fatalf("expected monster-hunter-now in ByGame, got %+v", store.ByGame)
	}
	if store.ByGame["monster-hunter-now"].IgdbId != "247545" || store.Daily["2026-05-04"]["monster-hunter-now"] != 60 {
		t.Fatalf("unexpected monster-hunter-now entry: %+v daily=%+v", store.ByGame["monster-hunter-now"], store.Daily)
	}
}
