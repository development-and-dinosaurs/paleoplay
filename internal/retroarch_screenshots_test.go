package internal

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestRetroArchScreenshots(t *testing.T) {
	dir, images := t.TempDir(), t.TempDir()
	modified := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, modified, modified); err != nil {
			t.Fatal(err)
		}
	}
	write("Pokemon - Red Version (UE)[!]-261220-125356.png", "red1")
	write("Pokemon - Red Version (UE)[!]-261220-132213.png", "red2")
	write("Pokemon Snap-261221-103557.png", "snap1")
	write("Pokemon Snap-cheevo-70542.png", "cheevo")
	write("pokemon snap surfing pikachu.png", "cheevo") // renamed achievement shot
	write("Pokemon Snap best one.png", "snap1")         // renamed copy
	write("Pokemon Red again.png", "red1")              // renamed copy of a published shot
	write("Pokemon Snap 2-261221-103557.png", "sequel") // different, unknown game
	write("Mystery Game-261221-103557.png", "mystery")  // unknown game
	write("notes.txt", "text")

	store := RetroArchPlaytimeStore{ByGame: map[string]RetroArchPlaytimeGame{
		"pokemon-red":  {Name: "Pokémon Red", Content: []string{"Pokemon - Red Version (UE)[!]"}, Platform: "Game Boy"},
		"pokemon-snap": {Name: "Pokémon Snap", Content: []string{"Pokemon Snap"}, Platform: "Nintendo 64"},
	}}
	games := []GameFile{
		{Slug: "pokemon-red", Name: "Pokémon Red", Sessions: []GameSession{
			{Date: "2026-12-20", Platform: "Game Boy", Images: []string{"images/posts/2026-12-20-pokemon-red-1.webp"}},
		}},
		{Slug: "pokemon-snap", Name: "Pokémon Snap"},
	}
	state := []string{"retroarch:Pokemon - Red Version (UE)[!]-261220-125356.png"}

	shots, duplicates, err := ScanRetroArchScreenshots(dir, state, store, games)
	if err != nil {
		t.Fatal(err)
	}
	if len(shots) != 3 || len(duplicates) != 2 {
		t.Fatalf("got %d shots and duplicates %v, want 3 shots and 2 duplicates", len(shots), duplicates)
	}

	// An image already on disk is never overwritten either.
	if err := os.WriteFile(filepath.Join(images, "2026-12-21-pokemon-snap-1.webp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	posts, err := GroupRetroArchScreenshots(shots, images)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("got %d posts, want 2", len(posts))
	}
	red, snap := posts[0].Post, posts[1].Post
	if red.Platform != "Game Boy" || red.Date != "2026-12-20" ||
		!slices.Equal(red.Images, []string{"images/posts/2026-12-20-pokemon-red-2.webp"}) {
		t.Errorf("red post = %+v", red)
	}
	if snap.Platform != "Nintendo 64" || snap.Date != "2026-12-21" ||
		!slices.Equal(snap.Images, []string{"images/posts/2026-12-21-pokemon-snap-2.webp", "images/posts/2026-12-21-pokemon-snap-3.webp"}) {
		t.Errorf("snap post = %+v", snap)
	}
}
