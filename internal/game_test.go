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
