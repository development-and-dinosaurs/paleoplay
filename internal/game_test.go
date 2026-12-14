package internal

import (
	"os"
	"testing"
)

func TestUpsertPostToGameFilePreservesManualFieldsAndMergesSessions(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	// Seed an existing game with manual status, rating, notes, and a previous session.
	seed := GameFile{
		Slug:      "terraria",
		Name:      "Terraria",
		IDs:       GameIDs{Steam: "105600"},
		Platforms: []string{"Steam"},
		Status:    "Beaten",
		Rating:    5,
		Notes:     "All-time classic",
		Sessions: []GameSession{
			{Date: "2020-07-07", Platform: "Steam", Images: []string{"images/posts/2020-07-07-terraria-1.webp"}},
		},
	}
	if err := WriteGameFile(seed); err != nil {
		t.Fatal(err)
	}

	// Upsert a new session on a later date + Android platform.
	err := UpsertPostToGameFile(PostData{
		Date:        "2026-12-12",
		Game:        "Terraria",
		Platform:    "Android",
		IgdbId:      "1879",
		IgdbSlug:    "terraria",
		Genres:      []string{"Adventure", "Indie"},
		ReleaseYear: 2011,
		Cover:       "images/covers/terraria.jpg",
		Images:      []string{"images/posts/2026-12-12-terraria-1.webp"},
		Paleoplay:   6,
	})
	if err != nil {
		t.Fatalf("UpsertPostToGameFile error: %v", err)
	}

	got, err := ReadGameFile(GameFilePath("terraria"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "Beaten" || got.Rating != 5 || got.Notes != "All-time classic" {
		t.Fatalf("manual fields were not preserved: %+v", got)
	}
	if got.IDs.Steam != "105600" || got.IDs.IGDB != "1879" || got.IDs.IGDBSlug != "terraria" {
		t.Fatalf("unexpected IDs: %+v", got.IDs)
	}
	if len(got.Platforms) != 2 {
		t.Fatalf("expected [Steam Android], got %v", got.Platforms)
	}
	if len(got.Sessions) != 2 || got.Sessions[0].Date != "2026-12-12" || got.Sessions[1].Date != "2020-07-07" {
		t.Fatalf("unexpected sessions: %+v", got.Sessions)
	}
	if got.FirstPlayed != "2020-07-07" || got.LastPlayed != "2026-12-12" {
		t.Fatalf("unexpected dates: %s -> %s", got.FirstPlayed, got.LastPlayed)
	}

	// Merge Steam playtime without clobbering existing fields.
	updated, err := MergeSteamPlaytimeIntoGames(GamesDir, []OwnedGame{
		{AppID: 105600, Name: "Terraria", PlaytimeForever: 1420, PlaytimeDeck: 180},
	})
	if err != nil || updated != 1 {
		t.Fatalf("MergeSteamPlaytimeIntoGames = (%d, %v), want (1, nil)", updated, err)
	}
	got, _ = ReadGameFile(GameFilePath("terraria"))
	if got.Playtime == nil || got.Playtime.Minutes != 1420 || got.Playtime.DeckMinutes != 180 {
		t.Fatalf("unexpected playtime: %+v", got.Playtime)
	}
}

func TestCleanGameNameSlugAndMultiFranchise(t *testing.T) {
	if got := CleanGameName("Assassin's Creed® III Remastered™"); got != "Assassin's Creed III Remastered" {
		t.Fatalf("CleanGameName = %q", got)
	}
	if got := GameSlug("Assassin's Creed® III Remastered™"); got != "assassins-creed-iii-remastered" {
		t.Fatalf("GameSlug = %q", got)
	}
	ig := normalizeIGDBGame(igdbGameResponse{
		ID:         1,
		Name:       "LEGO Jurassic World",
		Franchise:  &igdbNamed{Name: "LEGO"},
		Franchises: []igdbNamed{{Name: "LEGO"}, {Name: "Jurassic Park"}},
	})
	if len(ig.Franchises) != 2 || ig.Franchises[0] != "LEGO" || ig.Franchises[1] != "Jurassic Park" {
		t.Fatalf("unexpected franchises: %v", ig.Franchises)
	}
}

func TestHiddenGameSkippedByUpsertAndMerges(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	if err := WriteGameFile(GameFile{
		Slug:   "secret-game",
		Name:   "Secret Game",
		IDs:    GameIDs{Steam: "999999"},
		Hidden: true,
	}); err != nil {
		t.Fatalf("WriteGameFile: %v", err)
	}

	if err := UpsertPostToGameFile(PostData{
		Game:    "Secret Game",
		SteamId: "999999",
		Date:    "2026-12-13",
		Images:  []string{"images/posts/secret.webp"},
	}); err != nil {
		t.Fatalf("UpsertPostToGameFile: %v", err)
	}
	if updated, err := MergeSteamPlaytimeIntoGames(GamesDir, []OwnedGame{{AppID: 999999, PlaytimeForever: 120}}); err != nil || updated != 0 {
		t.Fatalf("MergeSteamPlaytimeIntoGames = (%d, %v), want (0, nil)", updated, err)
	}
	if updated, err := MergeSteamAchievementsIntoGames(GamesDir, map[string]GameAchievements{
		"999999": {Total: 10, UnlockedCount: 5},
	}); err != nil || updated != 0 {
		t.Fatalf("MergeSteamAchievementsIntoGames = (%d, %v), want (0, nil)", updated, err)
	}

	got, err := ReadGameFile(GameFilePath("secret-game"))
	if err != nil {
		t.Fatalf("ReadGameFile: %v", err)
	}
	if !got.Hidden || len(got.Sessions) != 0 || got.Playtime != nil || got.Achievements != nil {
		t.Fatalf("hidden game was modified: %+v", got)
	}
}

func TestUpsertPostToGameFileDeduplicatesByIGDBID(t *testing.T) {
	tmp := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	if err := WriteGameFile(GameFile{
		Slug:      "pokemon-tcg-pocket",
		Name:      "Pokémon TCG Pocket",
		Platforms: []string{"Android"},
		IDs:       GameIDs{IGDB: "288324", Android: "jp.pokemon.pokemontcgp"},
	}); err != nil {
		t.Fatal(err)
	}

	// Post arrives with accented IGDB title that would otherwise derive a new slug.
	if err := UpsertPostToGameFile(PostData{
		Date:     "2026-12-13",
		Game:     "Pokémon Trading Card Game Pocket",
		Platform: "Android",
		IgdbId:   "288324",
		Images:   []string{"2026-12-13-tcg-1.webp"},
	}); err != nil {
		t.Fatal(err)
	}

	// Canonical file should have the new session; duplicate slug must not exist.
	if _, err := os.Stat(GameFilePath("pok-mon-trading-card-game-pocket")); !os.IsNotExist(err) {
		t.Fatalf("expected no duplicate game file for accented slug")
	}
	got, err := ReadGameFile(GameFilePath("pokemon-tcg-pocket"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].Date != "2026-12-13" {
		t.Fatalf("expected session merged into pokemon-tcg-pocket, got %+v", got.Sessions)
	}
}
