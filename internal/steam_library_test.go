package internal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSyncSteamLibraryToGames(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "GetTagList"):
			w.Write([]byte(`{"response":{"tags":[{"tagid":1,"name":"Indie"},{"tagid":2,"name":"Cozy"},{"tagid":3,"name":"Cute"}]}}`))
			return
		case strings.Contains(r.URL.Path, "GetItems"):
			w.Write([]byte(`{"response":{"store_items":[{"appid":3788420,"tagids":[1,2]},{"appid":3164330,"tagids":[2,3]}]}}`))
			return
		}
		appID := r.URL.Query().Get("appids")
		switch appID {
		case "3788420":
			w.Write([]byte(`{"3788420":{"success":true,"data":{"type":"game","name":"Scratch Inc.","genres":[{"description":"Indie"}],"developers":["Square Enix Business Division 1"],"publishers":["Pub"]}}}`))
		case "993090":
			w.Write([]byte(`{"993090":{"success":true,"data":{"type":"application","name":"Lossless Scaling"}}}`))
		case "3135530":
			w.Write([]byte(`{"3135530":{"success":true,"data":{"type":"game","name":"Finn Dorset's Institute For Livestock Replication"}}}`))
		default:
			w.Write([]byte(`{"` + appID + `":{"success":false}}`))
		}
	}))
	defer srv.Close()

	origStore := steamStoreBaseURL
	origAPI := steamApiBaseURL
	origTagCache := tagNameCache
	origInterval := minRequestInterval
	origCover := steamCoverBaseURL
	steamStoreBaseURL = srv.URL
	steamApiBaseURL = srv.URL + "/"
	tagNameCache = nil
	minRequestInterval = 0
	steamCoverBaseURL = srv.URL // 404 for covers in test
	defer func() {
		steamStoreBaseURL = origStore
		steamApiBaseURL = origAPI
		tagNameCache = origTagCache
		minRequestInterval = origInterval
		steamCoverBaseURL = origCover
		ResetCoverCache()
	}()
	ResetCoverCache()

	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	// Pre-populate:
	// 1. An existing Android game that should get linked to Steam by slug
	if err := WriteGameFile(GameFile{
		Slug:        "infinity-nikki",
		Name:        "Infinity Nikki",
		Platforms:   []string{"Android"},
		FirstPlayed: "2025-01-13",
		LastPlayed:  "2025-01-13",
		Playtime: &GamePlaytime{
			Minutes:    26,
			ByPlatform: map[string]int{"Android": 26},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// 2. A hidden Steam game that must never be touched
	if err := WriteGameFile(GameFile{
		Slug:   "huniepop",
		Name:   "HuniePop",
		IDs:    GameIDs{Steam: "339800"},
		Hidden: true,
	}); err != nil {
		t.Fatal(err)
	}

	owned := []OwnedGame{
		{AppID: 339800, Name: "HuniePop", PlaytimeForever: 120, LastPlayed: 1736000000},
		{AppID: 3164330, Name: "Infinity Nikki", PlaytimeForever: 79, PlaytimeDeck: 45, LastPlayed: 1746562178},
		{AppID: 993090, Name: "Lossless Scaling", PlaytimeForever: 118, LastPlayed: 1750000000},
		{AppID: 3788420, Name: "Scratch Inc.", PlaytimeForever: 341, LastPlayed: 1765000000},
		{AppID: 3135530, Name: "Finn Dorset's Institute For Livestock Replication", PlaytimeForever: 4016, LastPlayed: 1755000000},
		{AppID: 12345, Name: "Unplayed Game", PlaytimeForever: 0, LastPlayed: 0},
	}

	// Cap at maxNew=1: should link Infinity Nikki, skip HuniePop & Lossless Scaling,
	// and create Scratch Inc. (most recently played) while deferring Finn Dorset.
	created, merged, skipped, err := SyncSteamLibraryToGames(GamesDir, owned, 1)
	if err != nil {
		t.Fatalf("SyncSteamLibraryToGames error: %v", err)
	}
	if created != 1 || merged != 1 || skipped != 3 {
		t.Fatalf("got (created=%d, merged=%d, skipped=%d), want (1, 1, 3)", created, merged, skipped)
	}

	// Verify Scratch Inc. was created with normalized developer & playtime
	scratch, err := ReadGameFile(filepath.Join(GamesDir, "scratch-inc.json"))
	if err != nil {
		t.Fatalf("expected scratch-inc.json: %v", err)
	}
	if scratch.IDs.Steam != "3788420" || scratch.Playtime.Minutes != 341 || scratch.Developers[0] != "Square Enix" {
		t.Fatalf("unexpected scratch-inc.json: %+v", scratch)
	}
	if len(scratch.SteamTags) != 2 || scratch.SteamTags[0] != "Indie" || scratch.SteamTags[1] != "Cozy" {
		t.Fatalf("unexpected scratch-inc steamTags: %v", scratch.SteamTags)
	}
	if _, err := os.Stat(filepath.Join(GamesDir, "lossless-scaling.json")); !os.IsNotExist(err) {
		t.Fatalf("expected non-game application lossless-scaling.json to be skipped")
	}

	// Verify Infinity Nikki was merged with Steam playtime + platform
	nikki, err := ReadGameFile(filepath.Join(GamesDir, "infinity-nikki.json"))
	if err != nil {
		t.Fatal(err)
	}
	if nikki.IDs.Steam != "3164330" || nikki.Playtime.Minutes != 105 || nikki.Playtime.ByPlatform["Steam"] != 79 || nikki.Playtime.DeckMinutes != 45 {
		t.Fatalf("unexpected merged infinity-nikki.json: %+v", nikki)
	}

	// Verify recomputeGameDates uses achievement timestamps when Sessions is empty
	scratch.Achievements = &GameAchievementsRecord{
		Total:         2,
		UnlockedCount: 1,
		Unlocked: []UnlockedAchievement{
			{ID: "A1", Name: "First", UnlockTime: time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC).Unix()},
		},
	}
	if err := WriteGameFile(scratch); err != nil {
		t.Fatal(err)
	}
	scratch2, err := ReadGameFile(filepath.Join(GamesDir, "scratch-inc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if scratch2.FirstPlayed != "2025-03-10" {
		t.Fatalf("FirstPlayed = %q, want 2025-03-10 from achievement unlock", scratch2.FirstPlayed)
	}
}

// A re-release sharing the original's title must not steal the existing game's
// Steam link (and vice versa via the store-name recheck), or the two apps swap
// the link back and forth on every sync.
func TestSyncSteamLibraryToGamesKeepsExistingSteamLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appID := r.URL.Query().Get("appids")
		switch appID {
		case "39140":
			// Library lists "(2013)" but the store still calls it "FINAL FANTASY VII".
			w.Write([]byte(`{"39140":{"success":true,"data":{"type":"game","name":"FINAL FANTASY VII"}}}`))
		default:
			w.Write([]byte(`{"` + appID + `":{"success":false}}`))
		}
	}))
	defer srv.Close()

	origStore, origAPI, origInterval, origCover := steamStoreBaseURL, steamApiBaseURL, minRequestInterval, steamCoverBaseURL
	steamStoreBaseURL, steamApiBaseURL, minRequestInterval, steamCoverBaseURL = srv.URL, srv.URL+"/", 0, srv.URL
	defer func() {
		steamStoreBaseURL, steamApiBaseURL, minRequestInterval, steamCoverBaseURL = origStore, origAPI, origInterval, origCover
		ResetCoverCache()
	}()
	ResetCoverCache()

	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	path := filepath.Join(GamesDir, "final-fantasy-vii.json")
	owned := []OwnedGame{
		{AppID: 39140, Name: "FINAL FANTASY VII (2013)", PlaytimeForever: 5699, LastPlayed: 1786988904},
		{AppID: 3837340, Name: "FINAL FANTASY VII", PlaytimeForever: 1, LastPlayed: 1796625162},
	}

	for _, tc := range []struct{ linked string }{
		{linked: "39140"},   // direct slug match by the re-release
		{linked: "3837340"}, // store-name recheck by the original
	} {
		if err := WriteGameFile(GameFile{
			Slug:      "final-fantasy-vii",
			Name:      "FINAL FANTASY VII",
			IDs:       GameIDs{Steam: tc.linked},
			Platforms: []string{"Steam"},
			Playtime:  &GamePlaytime{Minutes: 7, ByPlatform: map[string]int{"Steam": 7}},
		}); err != nil {
			t.Fatal(err)
		}
		for run := 0; run < 2; run++ {
			if _, merged, _, err := SyncSteamLibraryToGames(GamesDir, owned, 0); err != nil {
				t.Fatalf("linked=%s run %d: %v", tc.linked, run, err)
			} else if merged != 0 {
				t.Fatalf("linked=%s run %d: merged=%d, want 0", tc.linked, run, merged)
			}
			g, err := ReadGameFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if g.IDs.Steam != tc.linked || g.Playtime.ByPlatform["Steam"] != 7 {
				t.Fatalf("linked=%s run %d: got steam=%s playtime=%+v, want link and playtime unchanged", tc.linked, run, g.IDs.Steam, g.Playtime)
			}
		}
	}
}
