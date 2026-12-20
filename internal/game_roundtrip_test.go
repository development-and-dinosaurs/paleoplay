package internal

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// Every field the gamelog site reads must survive a load/write round trip.
// Paleoplay rewrites game files through GameFile, so any key it doesn't model
// is silently dropped (this happened to ids.nintendo, approximateDate, Xbox
// gamerscore and PSN trophy types).
func TestGameFileRoundTripKeepsAllKnownFields(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	const raw = `{
  "slug": "everything",
  "name": "Everything",
  "ids": {"steam": "1", "nintendo": "0100", "igdb": "2", "igdbSlug": "everything", "psn": "NPWR1", "xbox": "3", "android": "com.example"},
  "platforms": ["Steam"],
  "releaseYear": 2001,
  "cover": "images/covers/everything.jpg",
  "genres": ["Puzzle"],
  "developers": ["Dev"],
  "publishers": ["Pub"],
  "franchises": ["Series"],
  "tags": ["Single player"],
  "steamTags": ["Indie"],
  "playtime": {"minutes": 10, "deckMinutes": 5, "byPlatform": {"Steam": 10}},
  "firstPlayed": "2001-01-01",
  "lastPlayed": "2001-01-02",
  "approximateDate": true,
  "status": "100%",
  "rating": 4,
  "notes": "note",
  "sessions": [{"date": "2001-01-02", "platform": "Steam", "images": ["a.webp"], "backfill": true}],
  "achievements": {"total": 3, "unlockedCount": 2, "perfectedAt": 5, "lastPlaytimeMinutes": 10, "unlocked": [
    {"id": "xbox:1", "name": "A", "description": "d", "unlockTime": 978307200, "icon": "i", "gamerscore": 20},
    {"id": "T1", "name": "B", "unlockTime": 978307200, "rarity": 1.5, "type": "gold"}
  ]},
  "hidden": true,
  "paleoplay": 7
}`
	if err := os.MkdirAll(GamesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := GameFilePath("everything")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	g, err := ReadGameFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteGameFile(g); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want, got any
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(written, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("round trip changed the file.\nwant: %v\n got: %v", want, got)
	}
}

func TestMergeSteamAchievementsKeepsConsoleUnlocks(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	seed := GameFile{
		Slug:      "dead-rising",
		Name:      "Dead Rising",
		IDs:       GameIDs{Steam: "265550", Xbox: "1"},
		Platforms: []string{"Steam", "Xbox 360"},
		Achievements: &GameAchievementsRecord{Total: 50, UnlockedCount: 3, Unlocked: []UnlockedAchievement{
			{ID: "xbox:51", Name: "Gourmet", Gamerscore: 20},
			{ID: "xbox:1", Name: "Zombie Hunter", Gamerscore: 20},
			{ID: "OLD_STEAM", Name: "Stale Steam Unlock", UnlockTime: 1},
		}},
	}
	if err := WriteGameFile(seed); err != nil {
		t.Fatal(err)
	}
	if _, err := MergeSteamAchievementsIntoGames(GamesDir, map[string]GameAchievements{
		"265550": {Total: 50, UnlockedCount: 2, Unlocked: []UnlockedAchievement{
			{ID: "NEW_ACHIEVEMENT_1_0", Name: "Zombie Hunter", UnlockTime: 100},
			{ID: "NEW_ACHIEVEMENT_1_1", Name: "Zombie Killer", UnlockTime: 200},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	g, err := ReadGameFile(GameFilePath("dead-rising"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range g.Achievements.Unlocked {
		names = append(names, u.Name)
	}
	// Xbox-only "Gourmet" survives; "Zombie Hunter" is taken from Steam once;
	// the stale Steam-only entry is replaced by the fresh Steam list.
	want := []string{"Gourmet", "Zombie Hunter", "Zombie Killer"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("unlocked = %v, want %v", names, want)
	}
	if g.Achievements.UnlockedCount != 3 || g.Achievements.Total != 50 {
		t.Fatalf("counts = %d/%d, want 3/50", g.Achievements.UnlockedCount, g.Achievements.Total)
	}
}
