package internal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncPlaytimeBaselineAndDailyDeltas(t *testing.T) {
	tmp := t.TempDir()
	snapshot := filepath.Join(tmp, "data", "playtime.json")
	day := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

	// First run: establishes baseline, should NOT write a daily delta file.
	initial := []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1000, PlaytimeDeck: 200},
		{AppID: 400, Name: "Portal", PlaytimeForever: 120, PlaytimeDeck: 0},
	}
	written, dGames, dMin, err := SyncPlaytime(snapshot, initial, day)
	if err != nil {
		t.Fatalf("first SyncPlaytime error: %v", err)
	}
	if written != 2 || dGames != 0 || dMin != 0 {
		t.Fatalf("first run = (%d, %d, %d), want (2, 0, 0)", written, dGames, dMin)
	}
	yearPath := filepath.Join(tmp, "data", "playtime-2026.json")
	if _, err := os.Stat(yearPath); !os.IsNotExist(err) {
		t.Fatalf("expected no delta file on first baseline run")
	}

	// Second run: +45 min total (+30 on Deck) for Terraria, plus a brand-new game
	// played today (Portal 2), plus two historical games appearing for the first time
	// (old LastPlayed or >24h playtime) that must NOT be dumped onto today's delta.
	second := []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1045, PlaytimeDeck: 230},
		{AppID: 400, Name: "Portal", PlaytimeForever: 120, PlaytimeDeck: 0},
		{AppID: 620, Name: "Portal 2", PlaytimeForever: 60, PlaytimeDeck: 60, LastPlayed: day.Unix()},
		{AppID: 2845250, Name: "100 Istanbul Cats", PlaytimeForever: 8, LastPlayed: time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC).Unix()},
		{AppID: 4643500, Name: "Rex Summons a Meteor", PlaytimeForever: 4592, LastPlayed: day.Unix()},
	}
	_, dGames, dMin, err = SyncPlaytime(snapshot, second, day)
	if err != nil {
		t.Fatalf("second SyncPlaytime error: %v", err)
	}
	if dGames != 2 || dMin != 105 {
		t.Fatalf("second run deltas = (%d games, %d min), want (2, 105)", dGames, dMin)
	}

	// Third run on same day: +15 min more for Terraria should accumulate.
	third := []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1060, PlaytimeDeck: 230},
		{AppID: 400, Name: "Portal", PlaytimeForever: 120, PlaytimeDeck: 0},
		{AppID: 620, Name: "Portal 2", PlaytimeForever: 60, PlaytimeDeck: 60},
	}
	_, dGames, dMin, err = SyncPlaytime(snapshot, third, day)
	if err != nil {
		t.Fatalf("third SyncPlaytime error: %v", err)
	}
	if dGames != 1 || dMin != 15 {
		t.Fatalf("third run deltas = (%d games, %d min), want (1, 15)", dGames, dMin)
	}

	raw, err := os.ReadFile(yearPath)
	if err != nil {
		t.Fatal(err)
	}
	var yearLog map[string]map[string]PlaytimeDelta
	if err := json.Unmarshal(raw, &yearLog); err != nil {
		t.Fatal(err)
	}
	terraria := yearLog["2026-12-13"]["105600"]
	if terraria.Minutes != 60 || terraria.DeckMinutes != 30 {
		t.Fatalf("Terraria delta = %+v, want {Minutes:60 DeckMinutes:30}", terraria)
	}
	portal2 := yearLog["2026-12-13"]["620"]
	if portal2.Minutes != 60 || portal2.DeckMinutes != 60 {
		t.Fatalf("Portal 2 delta = %+v, want {Minutes:60 DeckMinutes:60}", portal2)
	}

	// Fourth run on 2027-01-01 02:37 UTC (morning cron) for a session played
	// 2026-12-31 23:00 UTC: must land in playtime-2026.json under 2026-12-31.
	newYearCron := time.Date(2027, 1, 1, 2, 37, 0, 0, time.UTC)
	nyeSession := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	fourth := []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1101, PlaytimeDeck: 230, LastPlayed: nyeSession.Unix()},
	}
	_, dGames, dMin, err = SyncPlaytime(snapshot, fourth, newYearCron)
	if err != nil {
		t.Fatalf("fourth SyncPlaytime error: %v", err)
	}
	if dGames != 1 || dMin != 41 {
		t.Fatalf("fourth run deltas = (%d, %d), want (1, 41)", dGames, dMin)
	}
	raw2026, err := os.ReadFile(yearPath)
	if err != nil {
		t.Fatal(err)
	}
	var log2026 map[string]map[string]PlaytimeDelta
	if err := json.Unmarshal(raw2026, &log2026); err != nil {
		t.Fatal(err)
	}
	if log2026["2026-12-31"]["105600"].Minutes != 41 {
		t.Fatalf("expected NYE session under 2026-12-31, got %+v", log2026["2026-12-31"])
	}
	if _, err := os.Stat(filepath.Join(tmp, "data", "playtime-2027.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no playtime-2027.json to be created for 2026-12-31 session")
	}
}

func TestSyncPlaytimeDisconnectedMigrationAndDeltas(t *testing.T) {
	tmp := t.TempDir()
	snapshot := filepath.Join(tmp, "data", "playtime.json")
	day := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	// Simulate an existing pre-disconnected playtime.json snapshot.
	oldSnapshot := map[string]PlaytimeEntry{
		"952040": {Name: "MUSYNX", Minutes: 4, LastPlayed: 1777094866},
		"365670": {Name: "Godot Engine", Minutes: 1000, LastPlayed: day.Unix()},
	}
	if err := writeJSONFile(snapshot, oldSnapshot); err != nil {
		t.Fatal(err)
	}

	// Migration run: MUSYNX has 113m historical disconnected playtime (no new online play),
	// Godot has 500m historical disconnected playtime + 20m genuine new online play.
	first := []OwnedGame{
		{AppID: 952040, Name: "MUSYNX", PlaytimeForever: 4, PlaytimeDisconnected: 113, LastPlayed: 1777094866},
		{AppID: 365670, Name: "Godot Engine", PlaytimeForever: 1020, PlaytimeDisconnected: 500, LastPlayed: day.Unix()},
	}
	written, dGames, dMin, err := SyncPlaytime(snapshot, first, day)
	if err != nil {
		t.Fatalf("migration SyncPlaytime error: %v", err)
	}
	if written != 2 {
		t.Fatalf("written = %d, want 2", written)
	}
	// Only Godot's 20m new online play should appear in today's delta; historical disconnected must not.
	if dGames != 1 || dMin != 20 {
		t.Fatalf("migration deltas = (%d, %d), want (1, 20)", dGames, dMin)
	}

	// Snapshot must now store combined totals + disconnectedMinutes.
	raw, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var snap map[string]PlaytimeEntry
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if snap["952040"].Minutes != 117 || snap["952040"].DisconnectedMinutes != 113 {
		t.Fatalf("MUSYNX snapshot = %+v, want Minutes=117 DisconnectedMinutes=113", snap["952040"])
	}
	if snap["365670"].Minutes != 1520 || snap["365670"].DisconnectedMinutes != 500 {
		t.Fatalf("Godot snapshot = %+v, want Minutes=1520 DisconnectedMinutes=500", snap["365670"])
	}

	// Subsequent run: new offline playtime (30m) on MUSYNX must be recorded in daily delta.
	nextDay := day.AddDate(0, 0, 1)
	second := []OwnedGame{
		{AppID: 952040, Name: "MUSYNX", PlaytimeForever: 4, PlaytimeDisconnected: 143, LastPlayed: nextDay.Unix()},
		{AppID: 365670, Name: "Godot Engine", PlaytimeForever: 1020, PlaytimeDisconnected: 500, LastPlayed: day.Unix()},
	}
	_, dGames, dMin, err = SyncPlaytime(snapshot, second, nextDay)
	if err != nil {
		t.Fatalf("subsequent SyncPlaytime error: %v", err)
	}
	if dGames != 1 || dMin != 30 {
		t.Fatalf("subsequent deltas = (%d, %d), want (1, 30)", dGames, dMin)
	}
}

func TestSyncAchievementsIncrementalAndPerfected(t *testing.T) {
	var playerCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "GetPlayerAchievements"):
			playerCalls.Add(1)
			switch r.URL.Query().Get("appid") {
			case "400":
				w.Write([]byte(`{"playerstats":{"success":true,"gameName":"Portal","achievements":[
					{"apiname":"ACH_1","achieved":1,"unlocktime":1356998400,"name":"Lab Rat","description":"Escaped"},
					{"apiname":"ACH_2","achieved":1,"unlocktime":1357084800,"name":"Cake","description":"Finished"}
				]}}`))
			case "999":
				w.WriteHeader(http.StatusBadRequest)
			default:
				http.NotFound(w, r)
			}
		case strings.Contains(r.URL.Path, "GetGlobalAchievementPercentagesForApp"):
			w.Write([]byte(`{"achievementpercentages":{"achievements":[
				{"name":"ACH_1","percent":65.432},
				{"name":"ACH_2","percent":12.34}
			]}}`))
		case strings.Contains(r.URL.Path, "GetSchemaForGame"):
			w.Write([]byte(`{"game":{"availableGameStats":{"achievements":[
				{"name":"ACH_1","icon":"https://steamcdn-a.akamaihd.net/steamcommunity/public/images/apps/400/ach1.jpg"},
				{"name":"ACH_2","icon":"https://steamcdn-a.akamaihd.net/steamcommunity/public/images/apps/400/ach2.jpg"}
			]}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origBase := steamApiBaseURL
	steamApiBaseURL = srv.URL + "/"
	defer func() { steamApiBaseURL = origBase }()

	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "data", "achievements.json")
	games := []OwnedGame{
		{AppID: 400, Name: "Portal", PlaytimeForever: 300},
		{AppID: 999, Name: "No Achievements Game", PlaytimeForever: 45},
		{AppID: 500, Name: "Unplayed", PlaytimeForever: 0},
	}

	fetched, skipped, failed, err := SyncAchievements(outPath, "76561198019050222", games, false)
	if err != nil {
		t.Fatalf("SyncAchievements error: %v", err)
	}
	if fetched != 2 || skipped != 0 || failed != 0 {
		t.Fatalf("first sync = (%d, %d, %d), want (2, 0, 0)", fetched, skipped, failed)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var store map[string]GameAchievements
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatal(err)
	}
	portal := store["400"]
	if portal.Total != 2 || portal.UnlockedCount != 2 || portal.PerfectedAt != 1357084800 {
		t.Fatalf("unexpected Portal achievements: %+v", portal)
	}
	if len(portal.Unlocked) != 2 || portal.Unlocked[0].Rarity != 65.4 || portal.Unlocked[1].Rarity != 12.3 {
		t.Fatalf("unexpected Portal rarities: %+v", portal.Unlocked)
	}
	if portal.Unlocked[0].Icon == "" || portal.Unlocked[1].Icon == "" {
		t.Fatalf("expected Portal achievement icons, got %+v", portal.Unlocked)
	}
	if store["999"].Total != 0 {
		t.Fatalf("expected 0 total for achievement-less game, got %+v", store["999"])
	}

	// Second run with unchanged playtime should skip both games with 0 API calls.
	callsBefore := playerCalls.Load()
	fetched, skipped, failed, err = SyncAchievements(outPath, "76561198019050222", games, false)
	if err != nil {
		t.Fatalf("second SyncAchievements error: %v", err)
	}
	if fetched != 0 || skipped != 2 || failed != 0 {
		t.Fatalf("second sync = (%d, %d, %d), want (0, 2, 0)", fetched, skipped, failed)
	}
	if playerCalls.Load() != callsBefore {
		t.Fatalf("expected 0 API calls on unchanged incremental sync")
	}
}

func TestSyncAchievementsIncludesLoggedSteamGamesNotInOwned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "GetPlayerAchievements"):
			if r.URL.Query().Get("appid") == "2845250" {
				w.Write([]byte(`{"playerstats":{"success":true,"gameName":"100 Istanbul Cats","achievements":[
					{"apiname":"CAT_1","achieved":1,"unlocktime":1736899200,"name":"Cat 1","description":"Found cat 1"}
				]}}`))
				return
			}
			http.NotFound(w, r)
		case strings.Contains(r.URL.Path, "GetGlobalAchievementPercentagesForApp"):
			w.Write([]byte(`{"achievementpercentages":{"achievements":[{"name":"CAT_1","percent":95.0}]}}`))
		case strings.Contains(r.URL.Path, "GetSchemaForGame"):
			w.Write([]byte(`{"game":{"availableGameStats":{"achievements":[{"name":"CAT_1","icon":"https://cdn.example/cat1.jpg"}]}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origBase := steamApiBaseURL
	steamApiBaseURL = srv.URL + "/"
	defer func() { steamApiBaseURL = origBase }()

	tmp := t.TempDir()
	gamesDir := filepath.Join(tmp, "data", "games")
	if err := os.MkdirAll(gamesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gamesDir, "100-istanbul-cats.json"), []byte(`{
		"slug": "100-istanbul-cats",
		"name": "100 Istanbul Cats",
		"ids": {"steam": "2845250"}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(tmp, "data", "achievements.json")
	// GetOwnedGames returned nothing, but data/games/100-istanbul-cats.json has ids.steam.
	fetched, skipped, failed, err := SyncAchievements(outPath, "76561198019050222", nil, false)
	if err != nil {
		t.Fatalf("SyncAchievements error: %v", err)
	}
	if fetched != 1 || skipped != 0 || failed != 0 {
		t.Fatalf("sync = (%d, %d, %d), want (1, 0, 0)", fetched, skipped, failed)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var store map[string]GameAchievements
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatal(err)
	}
	cats := store["2845250"]
	if cats.Total != 1 || cats.UnlockedCount != 1 || cats.Name != "100 Istanbul Cats" {
		t.Fatalf("unexpected 100 Istanbul Cats achievements: %+v", cats)
	}

	// A second incremental sync must still re-fetch fallback games (PlaytimeForever == 0)
	// because Steam didn't report playtime for them, so 0 == 0 cannot prove nothing changed.
	fetched2, skipped2, failed2, err := SyncAchievements(outPath, "76561198019050222", nil, false)
	if err != nil {
		t.Fatalf("second SyncAchievements error: %v", err)
	}
	if fetched2 != 1 || skipped2 != 0 || failed2 != 0 {
		t.Fatalf("second sync = (%d, %d, %d), want (1, 0, 0)", fetched2, skipped2, failed2)
	}
}

func TestNormalizeIGDBReleaseYearAndParentFallback(t *testing.T) {
	child := normalizeIGDBGame(igdbGameResponse{
		ID:   2,
		Name: "Remaster",
	})
	parent := normalizeIGDBGame(igdbGameResponse{
		ID:               1,
		Name:             "Original",
		FirstReleaseDate: 854668800, // 1997-01-31 UTC
		Collections:      []igdbNamed{{Name: "Broken Sword"}},
	})
	if parent.ReleaseYear != 1997 {
		t.Fatalf("parent.ReleaseYear = %d, want 1997", parent.ReleaseYear)
	}
	if parent.Franchise != "Broken Sword" {
		t.Fatalf("parent.Franchise = %q, want Broken Sword", parent.Franchise)
	}
	merged := mergeIGDBFallback(child, parent)
	if merged.ReleaseYear != 1997 || merged.Franchise != "Broken Sword" {
		t.Fatalf("merged = %+v, want ReleaseYear=1997 Franchise=Broken Sword", merged)
	}
}
