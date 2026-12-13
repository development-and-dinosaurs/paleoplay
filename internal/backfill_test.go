package internal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWritePlaytimeFiltersZeroAndWritesDeterministicJSON(t *testing.T) {
	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "data", "playtime.json")

	games := []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1420, LastPlayed: 1700000000},
		{AppID: 620, Name: "Portal 2", PlaytimeForever: 0, LastPlayed: 0},
		{AppID: 400, Name: "Portal", PlaytimeForever: 240, LastPlayed: 0},
	}

	n, err := WritePlaytime(outPath, games)
	if err != nil {
		t.Fatalf("WritePlaytime error: %v", err)
	}
	if n != 2 {
		t.Fatalf("written = %d, want 2", n)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]PlaytimeEntry
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 2 {
		t.Fatalf("len(parsed) = %d, want 2", len(parsed))
	}
	if parsed["105600"].Minutes != 1420 || parsed["105600"].LastPlayed != 1700000000 {
		t.Fatalf("unexpected Terraria entry: %+v", parsed["105600"])
	}
	if _, ok := parsed["620"]; ok {
		t.Fatalf("expected 0-minute game 620 to be excluded")
	}
}

func TestResolveBackfillDatePriority(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "GetPlayerAchievements") {
			if r.URL.Query().Get("appid") == "400" {
				w.Write([]byte(`{"playerstats":{"success":true,"achievements":[
					{"achieved":1,"unlocktime":1325376000},
					{"achieved":1,"unlocktime":1356998400},
					{"achieved":0,"unlocktime":0}
				]}}`))
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	origBase := steamApiBaseURL
	steamApiBaseURL = srv.URL + "/"
	defer func() { steamApiBaseURL = origBase }()

	// 1. Explicit CSV date wins over everything.
	if d, src := ResolveBackfillDate("2015-05-01", 1700000000, "76561198019050222", "400", "2020-01-01"); d != "2015-05-01" || src != "csv" {
		t.Fatalf("got (%q, %q), want (2015-05-01, csv)", d, src)
	}
	// 2. rtime_last_played wins when no CSV date.
	if d, src := ResolveBackfillDate("", 1700000000, "76561198019050222", "400", "2020-01-01"); d != "2023-11-14" || src != "last_played" {
		t.Fatalf("got (%q, %q), want (2023-11-14, last_played)", d, src)
	}
	// 3. Latest achievement unlocktime wins when last_played == 0 (1356998400 = 2013-01-01 UTC).
	if d, src := ResolveBackfillDate("", 0, "76561198019050222", "400", "2020-01-01"); d != "2013-01-01" || src != "achievement" {
		t.Fatalf("got (%q, %q), want (2013-01-01, achievement)", d, src)
	}
	// 4. Fallback date used when game has no achievements (HTTP 400).
	if d, src := ResolveBackfillDate("", 0, "76561198019050222", "999", "2018-01-01"); d != "2018-01-01" || src != "fallback" {
		t.Fatalf("got (%q, %q), want (2018-01-01, fallback)", d, src)
	}
	// 5. Empty when nothing is available.
	if d, src := ResolveBackfillDate("", 0, "76561198019050222", "999", ""); d != "" || src != "" {
		t.Fatalf("got (%q, %q), want empty", d, src)
	}
}

func TestParseBackfillCSVAndExistingSteamIDs(t *testing.T) {
	tmp := t.TempDir()
	csvPath := filepath.Join(tmp, "backfill.csv")
	csvData := "# comment\nsteamId,date\n400,2013-01-01\n620\n\n"
	if err := os.WriteFile(csvPath, []byte(csvData), 0644); err != nil {
		t.Fatal(err)
	}
	targets, err := ParseBackfillCSV(csvPath)
	if err != nil {
		t.Fatalf("ParseBackfillCSV error: %v", err)
	}
	if len(targets) != 2 || targets[0].SteamID != "400" || targets[0].Date != "2013-01-01" || targets[1].SteamID != "620" || targets[1].Date != "" {
		t.Fatalf("unexpected targets: %+v", targets)
	}

	postsDir := filepath.Join(tmp, "posts")
	if err := os.MkdirAll(postsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(postsDir, "2020-07-07-terraria.md"), []byte("---\nsteamId: 105600\n---\n"), 0644); err != nil {
		t.Fatal(err)
	}
	existing, err := ExistingSteamIDs(postsDir)
	if err != nil {
		t.Fatalf("ExistingSteamIDs error: %v", err)
	}
	if !existing["105600"] || existing["400"] {
		t.Fatalf("unexpected existing map: %+v", existing)
	}
}
