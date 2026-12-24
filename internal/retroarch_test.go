package internal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCleanRetroTitle(t *testing.T) {
	cases := map[string]string{
		"Legend of Zelda, The - A Link to the Past (USA)":    "The Legend of Zelda: A Link to the Past",
		"Legend of Zelda, The: A Link to the Past":           "The Legend of Zelda: A Link to the Past",
		"Super Mario World (USA).sfc":                        "Super Mario World",
		"Pokemon - Red Version (USA, Europe) (SGB Enhanced)": "Pokemon: Red Version",
		"~Hack~ Super Mario World [Subset - Bonus]":          "Super Mario World",
		"Pokemon Red Version | Pokemon Blue Version":         "Pokemon Red Version",
		"Final Fantasy VII (USA) (Disc 1)":                   "Final Fantasy VII",
		"Mr.Do!":                                             "Mr.Do!",
		"Super Mario Bros. 3":                                "Super Mario Bros. 3",
		"Castlevania - Symphony of the Night (USA) [!].chd":                    "Castlevania: Symphony of the Night",
		"Adventures of Batman & Robin, The (USA)":                              "The Adventures of Batman & Robin",
		"Hatsune_Miku_Bomb_Squad_v1-3":                                         "Hatsune Miku Bomb Squad",
		"[SHC] [contest2025] 1278 - Hatsune Miku in Sonic 1 (by Team Brickheads)": "Hatsune Miku in Sonic 1",
		"1942 (USA)":                                                           "1942",
		"Street Fighter V (USA)":                                               "Street Fighter V",
	}
	for in, want := range cases {
		if got := CleanRetroTitle(in); got != want {
			t.Errorf("CleanRetroTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func writeLog(t *testing.T, path, runtime, lastPlayed string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	body := `{"version": "1.0", "runtime": "` + runtime + `", "last_played": "` + lastPlayed + `"}`
	if err := os.WriteFile(path, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestScanRetroArchLogs(t *testing.T) {
	dir := t.TempDir()
	// Deck: aggregated and per-core logs for the same game; the aggregate wins.
	writeLog(t, filepath.Join(dir, "deck", "logs", "Super Mario World (USA).lrtl"), "1:00:00", "2026-12-18 20:00:00")
	writeLog(t, filepath.Join(dir, "deck", "logs", "Snes9x", "Super Mario World (USA).lrtl"), "1:00:00", "2026-12-18 20:00:00")
	// Deck: per-core only, two cores, summed.
	writeLog(t, filepath.Join(dir, "deck", "logs", "Genesis Plus GX", "Sonic (World).lrtl"), "0:10:00", "2026-12-01 10:00:00")
	writeLog(t, filepath.Join(dir, "deck", "logs", "PicoDrive", "Sonic (World).lrtl"), "0:05:00", "2026-12-02 10:00:00")
	// PC: same game as on the Deck, summed across devices. Hours past 24.
	writeLog(t, filepath.Join(dir, "pc", "logs", "Super Mario World (USA).lrtl"), "25:30:29", "2026-12-19 08:00:00")
	// Broken log is skipped.
	writeLog(t, filepath.Join(dir, "pc", "logs", "Broken.lrtl"), "nope", "")

	got, err := ScanRetroArchLogs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d runtimes, want 2: %+v", len(got), got)
	}
	sonic, smw := got[0], got[1]
	if sonic.Content != "Sonic (World)" || sonic.Minutes != 15 || sonic.LastPlayed.Day() != 2 {
		t.Errorf("sonic = %+v, want 15 min last played on the 2nd", sonic)
	}
	if smw.Content != "Super Mario World (USA)" || smw.Minutes != 60+1530 || smw.LastPlayed.Day() != 19 {
		t.Errorf("smw = %+v, want 1590 min last played on the 19th", smw)
	}
	// Cores come from per-core logs, even where an aggregate log won.
	if !slices.Equal(sonic.Cores, []string{"Genesis Plus GX", "PicoDrive"}) || !slices.Equal(smw.Cores, []string{"Snes9x"}) {
		t.Errorf("cores = %v / %v", sonic.Cores, smw.Cores)
	}

	// A bare logs folder passed directly also works.
	got, err = ScanRetroArchLogs(filepath.Join(dir, "deck", "logs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Minutes != 60 {
		t.Errorf("deck logs = %+v, want SMW at 60 min", got)
	}
}

func stubRA(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	origBase, origInterval := raBaseURL, raMinInterval
	raBaseURL, raMinInterval = srv.URL, 0
	t.Cleanup(func() {
		srv.Close()
		raBaseURL, raMinInterval = origBase, origInterval
	})
}

const raGame1Progress = `{
  "ID": 1, "Title": "Legend of Zelda, The: A Link to the Past", "ConsoleName": "SNES/Super Famicom",
  "NumDistinctPlayers": 200, "NumAchievements": 2, "UserTotalPlaytime": 5400,
  "Achievements": {
    "10": {"ID": 10, "Title": "Master Sword", "Description": "Pull it", "Points": 10, "BadgeName": "250336",
           "NumAwarded": 50, "DateEarned": "2026-12-18 19:00:00", "DateEarnedHardcore": "2026-12-18 19:00:00"},
    "11": {"ID": 11, "Title": "Ganon", "Description": "Beat him", "Points": 25, "BadgeName": "250337", "NumAwarded": 20}
  }
}`

func TestSyncRetroAchievementsIncremental(t *testing.T) {
	var gameFetches atomic.Int32
	stubRA(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.UserAgent(), "Go-http-client") {
			http.Error(w, "blocked", http.StatusForbidden)
			return
		}
		if r.URL.Query().Get("y") != "key" || r.URL.Query().Get("u") != "rex" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/API/API_GetUserCompletionProgress.php":
			w.Write([]byte(`{"Count": 1, "Total": 1, "Results": [{"GameID": 1, "Title": "Legend of Zelda, The: A Link to the Past", "ConsoleName": "SNES/Super Famicom", "MaxPossible": 2, "NumAwarded": 1, "MostRecentAwardedDate": "2026-12-18T19:00:00+00:00"}]}`))
		case "/API/API_GetUserRecentlyPlayedGames.php":
			w.Write([]byte(`[{"GameID": 1, "Title": "Legend of Zelda, The: A Link to the Past", "LastPlayed": "2026-12-18 20:00:00"}]`))
		case "/API/API_GetGameInfoAndUserProgress.php":
			gameFetches.Add(1)
			w.Write([]byte(raGame1Progress))
		default:
			http.NotFound(w, r)
		}
	})

	c := RAClient{User: "rex", APIKey: "key"}
	store := map[string]RAGameRecord{}
	fetched, skipped, failed, err := SyncRetroAchievements(c, store, false)
	if err != nil {
		t.Fatal(err)
	}
	if fetched != 1 || skipped != 0 || failed != 0 {
		t.Fatalf("first sync = (%d, %d, %d), want (1, 0, 0)", fetched, skipped, failed)
	}
	rec := store["1"]
	if rec.Total != 2 || rec.UnlockedCount != 1 || rec.PerfectedAt != 0 || rec.PlaytimeMinutes != 90 {
		t.Fatalf("record = %+v", rec)
	}
	u := rec.Unlocked[0]
	if u.ID != "ra:10" || u.Name != "Master Sword" || u.Points != 10 || !u.Hardcore || u.Rarity != 25 ||
		u.UnlockTime != time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC).Unix() ||
		!strings.HasSuffix(u.Icon, "/Badge/250336.png") {
		t.Fatalf("unlock = %+v", u)
	}

	// Nothing changed: no game fetch.
	fetched, skipped, _, err = SyncRetroAchievements(c, store, false)
	if err != nil {
		t.Fatal(err)
	}
	if fetched != 0 || skipped != 1 || gameFetches.Load() != 1 {
		t.Fatalf("second sync = (%d fetched, %d skipped, %d game calls), want (0, 1, 1)", fetched, skipped, gameFetches.Load())
	}

	// --refresh fetches anyway.
	if fetched, _, _, _ = SyncRetroAchievements(c, store, true); fetched != 1 {
		t.Fatalf("refresh fetched %d, want 1", fetched)
	}
}

func TestFetchRAGameWithoutAchievements(t *testing.T) {
	stubRA(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"ID": 5, "Title": "Obscure", "NumAchievements": 0, "UserTotalPlaytime": 600, "Achievements": []}`))
	})
	rec, err := RAClient{User: "rex", APIKey: "key"}.FetchRAGame(5)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Total != 0 || len(rec.Unlocked) != 0 || rec.PlaytimeMinutes != 10 {
		t.Fatalf("record = %+v", rec)
	}
}

func chdirTemp(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.MkdirAll(GamesDir, 0755); err != nil {
		t.Fatal(err)
	}
	return tmp
}

func TestSyncRetroArchIntoGames(t *testing.T) {
	tmp := chdirTemp(t)
	playtimePath := filepath.Join(tmp, "data", "retroarch-playtime.json")

	// The RetroArch Steam app's game file, which must end up hidden.
	if err := WriteGameFile(GameFile{Slug: "retroarch", Name: "RetroArch", IDs: GameIDs{Steam: RetroArchSteamAppID},
		Platforms: []string{"Steam"}, Playtime: &GamePlaytime{Minutes: 3000, ByPlatform: map[string]int{"Steam": 3000}}}); err != nil {
		t.Fatal(err)
	}
	// An existing game also played on Xbox: its Xbox playtime and unlocks stay.
	if err := WriteGameFile(GameFile{Slug: "the-legend-of-zelda-a-link-to-the-past", Name: "The Legend of Zelda: A Link to the Past",
		Platforms: []string{"Xbox"}, Status: "playing",
		Playtime: &GamePlaytime{Minutes: 30, ByPlatform: map[string]int{"Xbox": 30}},
		Achievements: &GameAchievementsRecord{Total: 1, UnlockedCount: 1, Unlocked: []UnlockedAchievement{
			{ID: "xbox:1", Name: "Xbox thing", UnlockTime: 100, Gamerscore: 10}}}}); err != nil {
		t.Fatal(err)
	}

	zelda := RAGameRecord{
		Name: "Legend of Zelda, The: A Link to the Past", Console: "SNES/Super Famicom", Total: 2, UnlockedCount: 1,
		PlaytimeMinutes: 90, LastPlayed: "2026-12-18 20:00:00",
		Unlocked: []UnlockedAchievement{{ID: "ra:10", Name: "Master Sword", UnlockTime: time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC).Unix(), Points: 10}},
	}
	metroid := RAGameRecord{Name: "Super Metroid", Total: 1, UnlockedCount: 1, PlaytimeMinutes: 45, LastPlayed: "2026-11-01 10:00:00",
		Unlocked: []UnlockedAchievement{{ID: "ra:20", Name: "Morph", UnlockTime: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC).Unix()}}}
	day1 := time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)
	in := RetroArchSyncInput{
		Runtimes: []RetroArchRuntime{
			{Content: "Legend of Zelda, The - A Link to the Past (USA)", Minutes: 120, LastPlayed: time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)},
			{Content: "Tetris (World)", Minutes: 15, LastPlayed: time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)},
			{Content: "Some Hack (Hack)", Minutes: 600},
		},
		RAGames:      map[string]RAGameRecord{"1": zelda, "2": metroid},
		Overrides:    map[string]string{"some hack": "ignore"},
		PlaytimePath: playtimePath,
		GamesDir:     GamesDir,
		Now:          day1,
	}
	res, err := SyncRetroArchIntoGames(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Games != 3 || res.Created != 2 || res.Ignored != 1 || !res.HidSteamApp || res.DeltaGames != 0 {
		t.Fatalf("first run = %+v", res)
	}

	if g, _ := ReadGameFile(GameFilePath("retroarch")); !g.Hidden {
		t.Errorf("RetroArch Steam game not hidden")
	}
	g, err := ReadGameFile(GameFilePath("the-legend-of-zelda-a-link-to-the-past"))
	if err != nil {
		t.Fatal(err)
	}
	// Logs win over RetroAchievements' 90 minutes.
	// Credited to the console RetroAchievements names, not to RetroArch.
	if g.Playtime.ByPlatform["SNES"] != 120 || g.Playtime.ByPlatform["Xbox"] != 30 || g.Playtime.Minutes != 150 {
		t.Errorf("zelda playtime = %+v", g.Playtime)
	}
	if g.IDs.RetroAchievements != "1" || g.Status != "playing" || !slices.Contains(g.Platforms, "SNES") || slices.Contains(g.Platforms, RetroArchPlatform) {
		t.Errorf("zelda = %+v", g)
	}
	// Xbox owns no Steam ID, but it has unlocks of its own, so its total stays.
	if g.Achievements.UnlockedCount != 2 || g.Achievements.Unlocked[0].ID != "xbox:1" || g.Achievements.Unlocked[1].ID != "ra:10" {
		t.Errorf("zelda achievements = %+v", g.Achievements)
	}
	if g.LastPlayed != "2026-12-18" {
		t.Errorf("zelda lastPlayed = %q", g.LastPlayed)
	}

	m, err := ReadGameFile(GameFilePath("super-metroid"))
	if err != nil {
		t.Fatal(err)
	}
	// No log: RetroAchievements' playtime. Only source of achievements: perfected.
	if m.Playtime.Minutes != 45 || m.Achievements.Total != 1 || m.Achievements.PerfectedAt == 0 || m.IDs.RetroAchievements != "2" {
		t.Errorf("metroid = %+v / %+v", m.Playtime, m.Achievements)
	}
	if _, err := os.Stat(GameFilePath("some-hack")); !os.IsNotExist(err) {
		t.Errorf("ignored game got a file")
	}

	// Second run: 30 more minutes of Zelda in the logs and a new game played
	// yesterday. RetroAchievements not queried this run: Metroid keeps 45.
	in.Runtimes[0].Minutes = 150
	in.Runtimes[0].LastPlayed = time.Date(2026, 12, 19, 6, 0, 0, 0, time.UTC)
	in.Runtimes = append(in.Runtimes, RetroArchRuntime{Content: "Kirby's Adventure (USA)", Minutes: 20, LastPlayed: time.Date(2026, 12, 18, 22, 0, 0, 0, time.UTC)})
	in.RAGames = nil
	res, err = SyncRetroArchIntoGames(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeltaGames != 2 || res.DeltaMinutes != 50 {
		t.Fatalf("second run deltas = %+v, want 2 games / 50 min", res)
	}
	store, _, err := loadRetroArchPlaytimeStore(playtimePath)
	if err != nil {
		t.Fatal(err)
	}
	if store.Daily["2026-12-19"]["the-legend-of-zelda-a-link-to-the-past"] != 30 || store.Daily["2026-12-18"]["kirbys-adventure"] != 20 {
		t.Errorf("daily = %+v", store.Daily)
	}
	if store.ByGame["super-metroid"].Minutes != 45 {
		t.Errorf("metroid lost its RetroAchievements minutes: %+v", store.ByGame["super-metroid"])
	}
	m, _ = ReadGameFile(GameFilePath("super-metroid"))
	if m.Achievements == nil || m.Achievements.UnlockedCount != 1 {
		t.Errorf("metroid lost its achievements on a logs-only run: %+v", m.Achievements)
	}

	// Third run: Metroid's log turns up for the first time. Switching source
	// mustn't count the log's lifetime total as today's play.
	in.Runtimes = append(in.Runtimes, RetroArchRuntime{Content: "Super Metroid (Japan, USA) (En,Ja)", Minutes: 300, LastPlayed: day1})
	res, err = SyncRetroArchIntoGames(in)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeltaGames != 0 {
		t.Fatalf("source switch recorded a delta: %+v", res)
	}
	m, _ = ReadGameFile(GameFilePath("super-metroid"))
	if m.Playtime.Minutes != 300 {
		t.Errorf("metroid playtime = %d, want 300 from the log", m.Playtime.Minutes)
	}
}

func TestSteamAchievementResyncKeepsRAUnlocks(t *testing.T) {
	chdirTemp(t)
	if err := WriteGameFile(GameFile{Slug: "sonic-mania", Name: "Sonic Mania", IDs: GameIDs{Steam: "584400"},
		Achievements: &GameAchievementsRecord{Unlocked: []UnlockedAchievement{{ID: "ra:5", Name: "Retro", UnlockTime: 50}}}}); err != nil {
		t.Fatal(err)
	}
	store := map[string]GameAchievements{"584400": {Name: "Sonic Mania", Total: 2, UnlockedCount: 1,
		Unlocked: []UnlockedAchievement{{ID: "STEAM_1", Name: "Steam one", UnlockTime: 60}}}}
	if _, err := MergeSteamAchievementsIntoGames(GamesDir, store); err != nil {
		t.Fatal(err)
	}
	g, _ := ReadGameFile(GameFilePath("sonic-mania"))
	if g.Achievements.UnlockedCount != 2 {
		t.Fatalf("Steam re-sync dropped RetroAchievements unlocks: %+v", g.Achievements)
	}
}

func TestSteamLibrarySyncSkipsRetroArch(t *testing.T) {
	chdirTemp(t)
	created, merged, skipped, err := SyncSteamLibraryToGames(GamesDir, []OwnedGame{{AppID: 1118310, Name: "RetroArch", PlaytimeForever: 500}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if created != 0 || merged != 0 || skipped != 1 {
		t.Fatalf("sync = (%d, %d, %d), want RetroArch skipped", created, merged, skipped)
	}
}

func TestPickBestPlatformMatchIgnoresAccentsAndPunctuation(t *testing.T) {
	results := []igdbGameResponse{
		{ID: 275104, Name: "Shin Pokemon: Red Version"},
		{ID: 1561, Name: "Pokémon Red Version"},
		{ID: 1559, Name: "Pokémon FireRed Version"},
	}
	if got := pickBestPlatformMatch(results, CleanRetroTitle("Pokemon - Red Version (UE)[!]"), igdbAndroidPlatformID); got.ID != 1561 {
		t.Fatalf("picked %d %q, want 1561 Pokémon Red Version", got.ID, got.Name)
	}
}

func TestMergeAndroidTakeoutIntoGamesWritesToTargetDir(t *testing.T) {
	cwd := chdirTemp(t)
	targetDir := filepath.Join(t.TempDir(), "custom-games")
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		t.Fatal(err)
	}
	store := AndroidPlaytimeStore{
		ByGame: map[string]AndroidPlaytimeGame{
			"outlanders": {Name: "Outlanders", PackageName: "com.example.outlanders", Minutes: 65, FirstPlayed: "2026-12-23", LastPlayed: "2026-12-23"},
		},
	}
	updated, err := MergeAndroidTakeoutIntoGames(targetDir, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if updated != 1 {
		t.Fatalf("updated = %d, want 1", updated)
	}
	if _, err := os.Stat(filepath.Join(targetDir, "outlanders.json")); err != nil {
		t.Fatalf("expected file in targetDir, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, GamesDir, "outlanders.json")); err == nil {
		t.Fatalf("unexpected file written to CWD %s", GamesDir)
	}
}

func TestSyncRetroArchPrefersEnrichedEntryOnDuplicateContent(t *testing.T) {
	tmp := chdirTemp(t)
	if err := WriteGameFile(GameFile{Slug: "hatsune-miku-bomb-squad", Name: "Hatsune Miku Bomb Squad!", Platforms: []string{"Game Boy Color"}, IDs: GameIDs{IGDB: "312961", RetroAchievements: "30725"}}); err != nil {
		t.Fatal(err)
	}
	if err := WriteGameFile(GameFile{Slug: "hatsune-miku-bomb-squad-v1-3", Name: "Hatsune_Miku_Bomb_Squad_v1-3", Platforms: []string{RetroArchPlatform}}); err != nil {
		t.Fatal(err)
	}
	playtimePath := filepath.Join(tmp, "data", "retroarch-playtime.json")
	if err := writeJSONFile(playtimePath, RetroArchPlaytimeStore{
		ByGame: map[string]RetroArchPlaytimeGame{
			"hatsune-miku-bomb-squad": {
				Name:      "Hatsune Miku Bomb Squad!",
				Content:   []string{"Hatsune_Miku_Bomb_Squad_v1-3"},
				RAGameIDs: []string{"30725"},
				IgdbId:    "312961",
				Platform:  "Game Boy Color",
				Minutes:   37,
			},
			"hatsune-miku-bomb-squad-v1-3": {
				Name:     "Hatsune_Miku_Bomb_Squad_v1-3",
				Content:  []string{"Hatsune_Miku_Bomb_Squad_v1-3"},
				Platform: RetroArchPlatform,
				Minutes:  38,
			},
		},
		Daily: map[string]map[string]int{},
	}); err != nil {
		t.Fatal(err)
	}
	runtimes := []RetroArchRuntime{
		{Content: "Hatsune_Miku_Bomb_Squad_v1-3", Minutes: 40, LastPlayed: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)},
	}
	if _, err := SyncRetroArchIntoGames(RetroArchSyncInput{
		Runtimes:     runtimes,
		PlaytimePath: playtimePath,
		GamesDir:     GamesDir,
		Now:          time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	g, err := ReadGameFile(GameFilePath("hatsune-miku-bomb-squad"))
	if err != nil {
		t.Fatal(err)
	}
	if g.Playtime == nil || g.Playtime.ByPlatform["Game Boy Color"] != 40 {
		t.Fatalf("expected enriched game to receive 40m, got %+v", g.Playtime)
	}
}

func TestSyncRetroArchKeepsSubsetsOutOfTheGame(t *testing.T) {
	tmp := chdirTemp(t)
	// A game file from an earlier build: RetroArch platform, subset ID and
	// subset unlocks merged in.
	if err := WriteGameFile(GameFile{Slug: "pokemon-red", Name: "Pokémon Red", Platforms: []string{"Game Boy", RetroArchPlatform},
		IDs:      GameIDs{RetroAchievements: "16084"},
		Playtime: &GamePlaytime{Minutes: 104, ByPlatform: map[string]int{RetroArchPlatform: 104}},
		Achievements: &GameAchievementsRecord{Total: 226, UnlockedCount: 2, Unlocked: []UnlockedAchievement{
			{ID: "ra:1", UnlockTime: 10}, {ID: "ra:2", UnlockTime: 20}}}}); err != nil {
		t.Fatal(err)
	}
	base := RAGameRecord{Name: "Pokémon Red", Console: "Game Boy", Total: 93, UnlockedCount: 1, PlaytimeMinutes: 109,
		Unlocked: []UnlockedAchievement{{ID: "ra:1", UnlockTime: 10}}}
	subset := RAGameRecord{Name: "Pokémon Red Version [Subset - Professor Oak Challenge]", Console: "Game Boy", Total: 133,
		UnlockedCount: 1, PlaytimeMinutes: 81, Unlocked: []UnlockedAchievement{{ID: "ra:2", UnlockTime: 20}}}
	res, err := SyncRetroArchIntoGames(RetroArchSyncInput{
		RAGames:      map[string]RAGameRecord{"724": base, "16084": subset},
		PlaytimePath: filepath.Join(tmp, "data", "retroarch-playtime.json"),
		GamesDir:     GamesDir,
		Now:          time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Games != 1 || res.Created != 0 {
		t.Fatalf("result = %+v", res)
	}
	g, _ := ReadGameFile(GameFilePath("pokemon-red"))
	if g.Achievements.Total != 93 || g.Achievements.UnlockedCount != 1 || g.Achievements.Unlocked[0].ID != "ra:1" {
		t.Errorf("achievements = %+v, want the base set only", g.Achievements)
	}
	if g.IDs.RetroAchievements != "724" {
		t.Errorf("RetroAchievements ID = %q, want the base set's", g.IDs.RetroAchievements)
	}
	// Overlapping set playtimes aren't summed; RetroArch minutes move to the console.
	if g.Playtime.Minutes != 109 || g.Playtime.ByPlatform["Game Boy"] != 109 || len(g.Playtime.ByPlatform) != 1 {
		t.Errorf("playtime = %+v", g.Playtime)
	}
	if !slices.Equal(g.Platforms, []string{"Game Boy"}) {
		t.Errorf("platforms = %v", g.Platforms)
	}
}

func TestSyncRetroArchCountFirstRun(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 20, 0, 0, time.UTC)
	runtimes := []RetroArchRuntime{
		{Content: "Pokemon - Red Version (UE)[!]", Minutes: 104, LastPlayed: time.Date(2026, 12, 20, 15, 41, 0, 0, time.UTC)},
		{Content: "Tetris (World)", Minutes: 3000, LastPlayed: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)},       // too long for one day
		{Content: "Kirby's Adventure (USA)", Minutes: 30, LastPlayed: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}, // not recent
	}
	for _, count := range []bool{false, true} {
		tmp := chdirTemp(t)
		res, err := SyncRetroArchIntoGames(RetroArchSyncInput{Runtimes: runtimes, GamesDir: GamesDir, Now: now,
			PlaytimePath: filepath.Join(tmp, "data", "retroarch-playtime.json"), CountFirstRun: count})
		if err != nil {
			t.Fatal(err)
		}
		store, _, _ := loadRetroArchPlaytimeStore(filepath.Join(tmp, "data", "retroarch-playtime.json"))
		if !count {
			if res.DeltaGames != 0 || len(store.Daily) != 0 {
				t.Errorf("first run without the flag recorded %+v", store.Daily)
			}
			continue
		}
		// Credited to the day it was played, not the day of the run.
		if res.DeltaGames != 1 || len(store.Daily) != 1 || store.Daily["2026-12-20"]["pokemon-red-version"] != 104 {
			t.Errorf("first run with the flag recorded %+v", store.Daily)
		}
	}
}

func TestRetroPlatform(t *testing.T) {
	tests := []struct {
		name      string
		raConsole string
		cores     []string
		prev      string
		existing  []string
		want      string
	}{
		{"RetroAchievements console", "SNES/Super Famicom", []string{"Gambatte"}, "", nil, "SNES"},
		{"unmapped console kept", "Virtual Boy", nil, "", nil, "Virtual Boy"},
		{"single-console core", "", []string{"Beetle PSX HW"}, "", nil, "PS1"},
		{"ambiguous core narrowed by game file", "", []string{"Gambatte", "TGB Dual"}, "", []string{"Steam", "Game Boy Color"}, "Game Boy Color"},
		{"ambiguous core, earlier choice", "", []string{"Gambatte"}, "Game Boy", nil, "Game Boy"},
		{"no hints, game file's retro console", "", nil, "", []string{"Xbox 360", "Sega Mega Drive"}, "Sega Mega Drive"},
		{"nothing to go on", "", []string{"Some Core"}, "", []string{"Steam"}, RetroArchPlatform},
	}
	for _, tt := range tests {
		if got := retroPlatform(tt.raConsole, tt.cores, tt.prev, tt.existing); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestSyncRetroArchReusesStoredContentMapping(t *testing.T) {
	tmp := chdirTemp(t)
	playtimePath := filepath.Join(tmp, "data", "retroarch-playtime.json")
	if err := WriteGameFile(GameFile{
		Slug:      "hatsune-miku-bomb-squad",
		Name:      "Hatsune Miku Bomb Squad!",
		IDs:       GameIDs{IGDB: "312961", RetroAchievements: "30725"},
		Platforms: []string{"Game Boy Color"},
	}); err != nil {
		t.Fatal(err)
	}
	store := RetroArchPlaytimeStore{
		ByGame: map[string]RetroArchPlaytimeGame{
			"hatsune-miku-bomb-squad": {
				Name:      "Hatsune Miku Bomb Squad!",
				Content:   []string{"Hatsune_Miku_Bomb_Squad_v1-3"},
				RAGameIDs: []string{"30725"},
				IgdbId:    "312961",
				Platform:  "Game Boy Color",
				Minutes:   38,
			},
		},
		Daily: map[string]map[string]int{},
	}
	if err := writeJSONFile(playtimePath, store); err != nil {
		t.Fatal(err)
	}
	res, err := SyncRetroArchIntoGames(RetroArchSyncInput{
		Runtimes:     []RetroArchRuntime{{Content: "Hatsune_Miku_Bomb_Squad_v1-3", Minutes: 45, LastPlayed: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}},
		PlaytimePath: playtimePath,
		GamesDir:     GamesDir,
		Now:          time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Games != 1 || res.Created != 0 {
		t.Fatalf("result = %+v, want 1 updated and 0 created", res)
	}
	g, err := ReadGameFile(GameFilePath("hatsune-miku-bomb-squad"))
	if err != nil {
		t.Fatal(err)
	}
	if g.Playtime == nil || g.Playtime.Minutes != 45 || g.Playtime.ByPlatform["Game Boy Color"] != 45 {
		t.Errorf("playtime = %+v, want 45m on Game Boy Color", g.Playtime)
	}
	if _, err := os.Stat(GameFilePath("hatsune-miku-bomb-squad-v1-3")); !os.IsNotExist(err) {
		t.Errorf("unexpected stub file created for hatsune-miku-bomb-squad-v1-3")
	}
}

func TestWithoutRetroArch(t *testing.T) {
	got := withoutRetroArch([]OwnedGame{{AppID: 620}, {AppID: 1118310, Name: "RetroArch"}, {AppID: 440}})
	if len(got) != 2 || got[0].AppID != 620 || got[1].AppID != 440 {
		t.Fatalf("got %+v", got)
	}
}
