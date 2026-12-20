package internal

import (
	"testing"
	"time"
)

func TestGameSlug(t *testing.T) {
	cases := map[string]string{
		// Accents fold to ASCII rather than splitting the word.
		"Pokémon GO":                       "pokemon-go",
		"Pokémon Trading Card Game Pocket": "pokemon-trading-card-game-pocket",
		"Pokémon Go: Hidden Gems":          "pokemon-go-hidden-gems",
		"Ōkami HD":                         "okami-hd",
		"Señor Spinach":                    "senor-spinach",
		"Straße":                           "strasse",
		"Æon Flux":                         "aeon-flux",
		"Ｆｕｌｌ Ｗｉｄｔｈ":                       "full-width",
		// Every apostrophe variant is removed, never turned into a hyphen.
		"Assassin's Creed":                   "assassins-creed",
		"Assassin’s Creed":                   "assassins-creed",
		"Assassin‘s Creed":                   "assassins-creed",
		"Assassinʼs Creed":                   "assassins-creed",
		"Assassin`s Creed":                   "assassins-creed",
		"Assassin´s Creed":                   "assassins-creed",
		"Bladestorm: The Hundred Years' War": "bladestorm-the-hundred-years-war",
		// Trademarks and other punctuation.
		"Crash Bandicoot™ 4: It’s About Time":                                 "crash-bandicoot-4-its-about-time",
		"LEGO® Bricktales":                                                    "lego-bricktales",
		"Legacy of Kain™ Soul Reaver 1&2 Remastered":                          "legacy-of-kain-soul-reaver-1-2-remastered",
		"I Love You, Colonel Sanders! A Finger Lickin’ Good Dating Simulator": "i-love-you-colonel-sanders-a-finger-lickin-good-dating-simulator",
		"CRISIS CORE –FINAL FANTASY VII– REUNION":                             "crisis-core-final-fantasy-vii-reunion",
		"Sonic Adventure™ 2 ":                                                 "sonic-adventure-2",
		// Scripts with no Latin transliteration are dropped.
		"Angels with Scaly Wings / 鱗羽の天使": "angels-with-scaly-wings",
		"": "",
	}
	for in, want := range cases {
		if got := GameSlug(in); got != want {
			t.Errorf("GameSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImageFileNamesUseGameSlug(t *testing.T) {
	if got, want := ImageFileName("2026-12-18", "Pokémon GO", 1), "2026-12-18-pokemon-go-1.webp"; got != want {
		t.Errorf("ImageFileName = %q, want %q", got, want)
	}
	if got, want := ImageFileName("2026-12-18", "鱗羽の天使", 2), "2026-12-18-untitled-2.webp"; got != want {
		t.Errorf("ImageFileName = %q, want %q", got, want)
	}
	s := Screenshot{Game: "Death's Door", Date: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	if got, want := s.FileName(3), "2026-12-01-deaths-door-3.webp"; got != want {
		t.Errorf("Screenshot.FileName = %q, want %q", got, want)
	}
}
