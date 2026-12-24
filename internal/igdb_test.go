package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGetIGDBGamePrefersAndroidAndSupportsIDOverride(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(twitchTokenResponse{AccessToken: "test-token"})
	}))
	defer tokenSrv.Close()

	igdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Client-ID") != "cid" || r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		q := string(body)

		switch {
		case strings.Contains(q, `search "Diablo Immortal"`):
			json.NewEncoder(w).Encode([]igdbGameResponse{
				{ID: 1, Name: "Diablo Immortal: Collector's Edition", Platforms: []int{6}},
				{
					ID:                 111469,
					Name:               "Diablo Immortal",
					Platforms:          []int{6, 34, 39},
					Genres:             []igdbNamed{{Name: "Role-playing (RPG)"}, {Name: "Hack and slash/Beat 'em up"}},
					Themes:             []igdbNamed{{Name: "Action"}, {Name: "Fantasy"}},
					GameModes:          []igdbNamed{{Name: "Single player"}, {Name: "Multiplayer"}},
					PlayerPerspectives: []igdbNamed{{Name: "Bird view / Isometric"}},
					Franchise:          &igdbNamed{Name: "Diablo"},
					InvolvedCompanies: []igdbInvolvedCompany{
						{Developer: true, Publisher: true, Company: igdbNamed{Name: "Blizzard Entertainment"}},
						{Developer: true, Publisher: false, Company: igdbNamed{Name: "NetEase Games"}},
					},
				},
			})
		case strings.Contains(q, "where id = 99999"):
			json.NewEncoder(w).Encode([]igdbGameResponse{
				{ID: 99999, Name: "Override Game", Platforms: []int{34}},
			})
		default:
			json.NewEncoder(w).Encode([]igdbGameResponse{})
		}
	}))
	defer igdbSrv.Close()

	origTokenURL, origGamesURL := twitchTokenURL, igdbGamesURL
	twitchTokenURL, igdbGamesURL = tokenSrv.URL, igdbSrv.URL
	InitIGDB("cid", "csecret")
	t.Cleanup(func() {
		twitchTokenURL, igdbGamesURL = origTokenURL, origGamesURL
		InitIGDB("", "")
	})

	game, err := GetIGDBGame("Diablo Immortal")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if game.ID != 111469 || game.Name != "Diablo Immortal" || game.Franchise != "Diablo" {
		t.Fatalf("unexpected game: %+v", game)
	}
	if len(game.Developers) != 2 || len(game.Publishers) != 1 || game.Publishers[0] != "Blizzard Entertainment" {
		t.Fatalf("unexpected companies: devs=%v pubs=%v", game.Developers, game.Publishers)
	}
	wantTags := []string{"Action", "Fantasy", "Single player", "Multiplayer", "Bird view / Isometric"}
	if len(game.Tags) != len(wantTags) {
		t.Fatalf("tags = %v, want %v", game.Tags, wantTags)
	}
	for i, w := range wantTags {
		if game.Tags[i] != w {
			t.Fatalf("tags[%d] = %q, want %q", i, game.Tags[i], w)
		}
	}

	overrideGame, err := GetIGDBGame("igdb:99999")
	if err != nil {
		t.Fatalf("unexpected override error: %v", err)
	}
	if overrideGame.ID != 99999 || overrideGame.Name != "Override Game" {
		t.Fatalf("unexpected override game: %+v", overrideGame)
	}

	_, err = GetIGDBGame("Nonexistent Game")
	if !errors.Is(err, ErrIGDBNotFound) {
		t.Fatalf("err = %v, want ErrIGDBNotFound", err)
	}
}

func TestGetIGDBGameBySteamID(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(twitchTokenResponse{AccessToken: "test-token"})
	}))
	defer tokenSrv.Close()

	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		if strings.Contains(q, `uid = "2324650"`) {
			json.NewEncoder(w).Encode([]igdbExternalGameResponse{{Game: 243385}})
			return
		}
		json.NewEncoder(w).Encode([]igdbExternalGameResponse{})
	}))
	defer extSrv.Close()

	gamesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		switch {
		case strings.Contains(q, "where id = (243385)"):
			json.NewEncoder(w).Encode([]igdbGameResponse{{
				ID:                 243385,
				Name:               "The Murder of Sonic the Hedgehog",
				Platforms:          []int{6},
				Genres:             []igdbNamed{{Name: "Visual Novel"}},
				Themes:             []igdbNamed{{Name: "Comedy"}, {Name: "Mystery"}},
				GameModes:          []igdbNamed{{Name: "Single player"}},
				PlayerPerspectives: []igdbNamed{{Name: "Text"}},
				Franchises:         []igdbNamed{{Name: "Sonic The Hedgehog"}},
			}})
		case strings.Contains(q, `search "Unlinked Steam Game"`):
			json.NewEncoder(w).Encode([]igdbGameResponse{{
				ID:        777,
				Name:      "Unlinked Steam Game",
				Platforms: []int{6},
				Themes:    []igdbNamed{{Name: "Fantasy"}},
			}})
		default:
			json.NewEncoder(w).Encode([]igdbGameResponse{})
		}
	}))
	defer gamesSrv.Close()

	origTokenURL, origGamesURL, origExtURL := twitchTokenURL, igdbGamesURL, igdbExternalGamesURL
	twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = tokenSrv.URL, gamesSrv.URL, extSrv.URL
	InitIGDB("cid", "csecret")
	t.Cleanup(func() {
		twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = origTokenURL, origGamesURL, origExtURL
		InitIGDB("", "")
	})

	game, err := GetIGDBGameBySteamID("2324650", "The Murder of Sonic the Hedgehog")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if game.ID != 243385 || game.Franchise != "Sonic The Hedgehog" {
		t.Fatalf("unexpected game: %+v", game)
	}
	if len(game.Tags) != 4 || game.Tags[0] != "Comedy" || game.Tags[3] != "Text" {
		t.Fatalf("unexpected tags: %v", game.Tags)
	}

	fallback, err := GetIGDBGameBySteamID("9999999", "Unlinked Steam Game")
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if fallback.ID != 777 || len(fallback.Tags) != 1 || fallback.Tags[0] != "Fantasy" {
		t.Fatalf("unexpected fallback game: %+v", fallback)
	}
}

func TestIGDBVersionParentFallback(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(twitchTokenResponse{AccessToken: "test-token"})
	}))
	defer tokenSrv.Close()

	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]igdbExternalGameResponse{{Game: 392808}})
	}))
	defer extSrv.Close()

	gamesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		switch {
		case strings.Contains(q, "where id = (392808)"):
			json.NewEncoder(w).Encode([]igdbGameResponse{{
				ID:            392808,
				Name:          "Final Fantasy VII (Steam Port)",
				Platforms:     []int{6},
				Genres:        []igdbNamed{{Name: "Role-playing (RPG)"}},
				VersionParent: 427,
			}})
		case strings.Contains(q, "where id = 427"):
			json.NewEncoder(w).Encode([]igdbGameResponse{{
				ID:                 427,
				Name:               "Final Fantasy VII",
				Genres:             []igdbNamed{{Name: "Adventure"}},
				Themes:             []igdbNamed{{Name: "Fantasy"}, {Name: "Science fiction"}},
				GameModes:          []igdbNamed{{Name: "Single player"}},
				PlayerPerspectives: []igdbNamed{{Name: "Bird view / Isometric"}},
				Franchise:          &igdbNamed{Name: "Final Fantasy"},
				InvolvedCompanies: []igdbInvolvedCompany{
					{Developer: true, Publisher: true, Company: igdbNamed{Name: "Square"}},
				},
			}})
		default:
			json.NewEncoder(w).Encode([]igdbGameResponse{})
		}
	}))
	defer gamesSrv.Close()

	origTokenURL, origGamesURL, origExtURL := twitchTokenURL, igdbGamesURL, igdbExternalGamesURL
	twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = tokenSrv.URL, gamesSrv.URL, extSrv.URL
	InitIGDB("cid", "csecret")
	t.Cleanup(func() {
		twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = origTokenURL, origGamesURL, origExtURL
		InitIGDB("", "")
	})

	game, err := GetIGDBGameBySteamID("39140", "FINAL FANTASY VII")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if game.ID != 392808 || game.Name != "Final Fantasy VII (Steam Port)" {
		t.Fatalf("should preserve port ID and name, got %+v", game)
	}
	if len(game.Genres) != 1 || game.Genres[0] != "Role-playing (RPG)" {
		t.Fatalf("should preserve port genres, got %v", game.Genres)
	}
	if game.Franchise != "Final Fantasy" {
		t.Fatalf("franchise = %q, want Final Fantasy", game.Franchise)
	}
	if len(game.Developers) != 1 || game.Developers[0] != "Square" {
		t.Fatalf("developers = %v, want [Square]", game.Developers)
	}
	if len(game.Tags) != 4 || game.Tags[0] != "Fantasy" || game.Tags[3] != "Bird view / Isometric" {
		t.Fatalf("tags = %v, want 4 inherited tags", game.Tags)
	}
}

func TestIGDBMissesAreCached(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(twitchTokenResponse{AccessToken: "test-token"})
	}))
	defer tokenSrv.Close()

	extHits := 0
	extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		extHits++
		json.NewEncoder(w).Encode([]igdbExternalGameResponse{})
	}))
	defer extSrv.Close()

	gamesHits := 0
	gamesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gamesHits++
		json.NewEncoder(w).Encode([]igdbGameResponse{})
	}))
	defer gamesSrv.Close()

	origTokenURL, origGamesURL, origExtURL := twitchTokenURL, igdbGamesURL, igdbExternalGamesURL
	twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = tokenSrv.URL, gamesSrv.URL, extSrv.URL
	InitIGDB("cid", "csecret")
	t.Cleanup(func() {
		twitchTokenURL, igdbGamesURL, igdbExternalGamesURL = origTokenURL, origGamesURL, origExtURL
		InitIGDB("", "")
	})

	for i := 0; i < 3; i++ {
		_, err := GetIGDBGameBySteamID("123456", "Missing Game")
		if !errors.Is(err, ErrIGDBNotFound) {
			t.Fatalf("call %d: err = %v, want ErrIGDBNotFound", i, err)
		}
	}
	if extHits != 1 || gamesHits != 1 {
		t.Fatalf("expected 1 ext hit and 1 games hit, got ext=%d games=%d", extHits, gamesHits)
	}
}

func TestTinifyFile(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shrink":
			data, _ := io.ReadAll(r.Body)
			if !bytes.Equal(data, []byte("fake-png-bytes")) {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			w.Header().Set("Location", srv.URL+"/output/abc")
			w.WriteHeader(http.StatusCreated)
		case "/output/abc":
			w.Write([]byte("fake-webp-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origURL := tinifyShrinkURL
	tinifyShrinkURL = srv.URL + "/shrink"
	InitTinify("test-key")
	t.Cleanup(func() {
		tinifyShrinkURL = origURL
	})

	imgPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(imgPath, []byte("fake-png-bytes"), 0644); err != nil {
		t.Fatal(err)
	}

	out, err := TinifyFile(imgPath)
	if err != nil {
		t.Fatalf("TinifyFile error: %v", err)
	}
	if string(out) != "fake-webp-bytes" {
		t.Fatalf("got %q, want %q", string(out), "fake-webp-bytes")
	}
}

func TestNormalizeCompanyName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Square Enix Business Division 3", "Square Enix"},
		{"Square Enix Creative Business Unit I", "Square Enix"},
		{"Square Enix Creative Studio 1", "Square Enix"},
		{"Square Enix 1st Production Department", "Square Enix"},
		{"Square Enix Product Development Division 1", "Square Enix"},
		{"Square Enix Montréal", "Square Enix Montréal"},
		{"Nintendo EPD Production Group No. 8", "Nintendo"},
		{"Nintendo EAD Software Development Group No.2", "Nintendo"},
		{"Nintendo Entertainment Planning & Development", "Nintendo"},
		{"Nintendo Entertainment Analysis & Development", "Nintendo"},
		{"Capcom Production Studio 1", "Capcom"},
		{"Capcom Development Division 2", "Capcom"},
		{"Sega Corporation", "Sega"},
		{"Ubisoft Montreal", "Ubisoft Montreal"},
		{"Ubisoft Montpellier", "Ubisoft Montpellier"},
	}
	for _, tc := range cases {
		if got := NormalizeCompanyName(tc.in); got != tc.want {
			t.Errorf("NormalizeCompanyName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeIGDBGameCrossoverFranchises(t *testing.T) {
	cases := []struct {
		name           string
		resp           igdbGameResponse
		wantFranchises []string
	}{
		{
			name: "dual-IP game keeps both franchises",
			resp: igdbGameResponse{
				Name:       "LEGO Jurassic World",
				Franchise:  &igdbNamed{Name: "Jurassic Park"},
				Franchises: []igdbNamed{{Name: "LEGO"}},
			},
			wantFranchises: []string{"Jurassic Park", "LEGO"},
		},
		{
			name: "three franchises kept",
			resp: igdbGameResponse{
				Name:       "KINGDOM HEARTS FINAL MIX",
				Franchise:  &igdbNamed{Name: "Kingdom Hearts"},
				Franchises: []igdbNamed{{Name: "Disney"}, {Name: "Final Fantasy"}},
			},
			wantFranchises: []string{"Kingdom Hearts", "Disney", "Final Fantasy"},
		},
		{
			name: "bundle keeps every franchise it contains",
			resp: igdbGameResponse{
				Name:     "Sonic's Ultimate Genesis Collection",
				GameType: 3,
				Franchises: []igdbNamed{
					{Name: "Sonic the Hedgehog"}, {Name: "Golden Axe"}, {Name: "Shinobi"}, {Name: "Phantasy Star"},
				},
				Collections: []igdbNamed{{Name: "Sega Vintage Collection"}},
			},
			wantFranchises: []string{"Sonic the Hedgehog", "Golden Axe", "Shinobi", "Phantasy Star", "Sega Vintage Collection"},
		},
		{
			name: "crossover dump with primary franchise collapses to primary",
			resp: igdbGameResponse{
				Name:      "Mario Kart 8 Deluxe",
				Franchise: &igdbNamed{Name: "Mario"},
				Franchises: []igdbNamed{
					{Name: "The Legend of Zelda"},
					{Name: "Animal Crossing"},
					{Name: "F-Zero"},
					{Name: "Splatoon"},
				},
				Collections: []igdbNamed{{Name: "Mario Kart"}},
			},
			wantFranchises: []string{"Mario"},
		},
		{
			name: "crossover dump without primary franchise falls back to collections",
			resp: igdbGameResponse{
				Name: "Super Smash Bros. Ultimate",
				Franchises: []igdbNamed{
					{Name: "Metroid"},
					{Name: "Kirby"},
					{Name: "Final Fantasy"},
					{Name: "Street Fighter"},
				},
				Collections: []igdbNamed{{Name: "Super Smash Bros."}},
			},
			wantFranchises: []string{"Super Smash Bros."},
		},
		{
			name: "non-crossover merges parent collections and deduplicates case-insensitively",
			resp: igdbGameResponse{
				Name:        "STEINS;GATE",
				Franchise:   &igdbNamed{Name: "Steins;Gate"},
				Collections: []igdbNamed{{Name: "STEINS;GATE"}, {Name: "Science Adventure"}},
			},
			wantFranchises: []string{"Steins;Gate", "Science Adventure"},
		},
		{
			name: "crossover dump without primary franchise or collections clears franchises",
			resp: igdbGameResponse{
				Name: "MultiVersus",
				Franchises: []igdbNamed{
					{Name: "Batman"},
					{Name: "Adventure Time"},
					{Name: "Game of Thrones"},
					{Name: "Looney Tunes"},
				},
			},
			wantFranchises: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeIGDBGame(tc.resp)
			if len(got.Franchises) != len(tc.wantFranchises) {
				t.Fatalf("Franchises = %v, want %v", got.Franchises, tc.wantFranchises)
			}
			for i := range tc.wantFranchises {
				if got.Franchises[i] != tc.wantFranchises[i] {
					t.Fatalf("Franchises[%d] = %q, want %q (full=%v)", i, got.Franchises[i], tc.wantFranchises[i], got.Franchises)
				}
			}
		})
	}
}

func TestGetIGDBGamePrefersParentNamedLikeSearch(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(twitchTokenResponse{AccessToken: "test-token"})
	}))
	defer tokenSrv.Close()
	igdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := string(body)
		switch {
		case strings.Contains(q, `search "Pokémon GO"`):
			// IGDB leaves the base game out and returns only its seasons.
			json.NewEncoder(w).Encode([]igdbGameResponse{
				{ID: 102873, Name: "Pokémon: Let's Go, Eevee!", Platforms: []int{130}, ParentGame: 1512},
				{ID: 383003, Name: "Pokémon Go: Hidden Gems", Platforms: []int{34, 39}, ParentGame: 12515},
			})
		case strings.Contains(q, "where id = 12515"):
			json.NewEncoder(w).Encode([]igdbGameResponse{{ID: 12515, Name: "Pokémon GO", Platforms: []int{34, 39}}})
		case strings.Contains(q, `search "Some Game"`):
			json.NewEncoder(w).Encode([]igdbGameResponse{
				{ID: 1, Name: "Something Else", Platforms: []int{6}},
				{ID: 2, Name: "Some Game: Season 3", Platforms: []int{34}, ParentGame: 3},
			})
		case strings.Contains(q, "where id = 3"):
			json.NewEncoder(w).Encode([]igdbGameResponse{{ID: 3, Name: "Some Other Parent", Platforms: []int{34}}})
		default:
			json.NewEncoder(w).Encode([]igdbGameResponse{})
		}
	}))
	defer igdbSrv.Close()

	origTokenURL, origGamesURL := twitchTokenURL, igdbGamesURL
	twitchTokenURL, igdbGamesURL = tokenSrv.URL, igdbSrv.URL
	InitIGDB("cid", "csecret")
	t.Cleanup(func() {
		twitchTokenURL, igdbGamesURL = origTokenURL, origGamesURL
		InitIGDB("", "")
	})

	game, err := GetIGDBGame("Pokémon GO")
	if err != nil {
		t.Fatal(err)
	}
	if game.ID != 12515 || game.Name != "Pokémon GO" {
		t.Fatalf("got %d %q, want the base game 12515", game.ID, game.Name)
	}

	// A parent with a different name is not swapped in.
	game, err = GetIGDBGame("Some Game")
	if err != nil {
		t.Fatal(err)
	}
	if game.ID != 2 {
		t.Fatalf("got %d %q, want the season entry 2", game.ID, game.Name)
	}
}

func TestFindGameByAndroidPackage(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.MkdirAll(GamesDir, 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"pokemon-go.json": `{"slug":"pokemon-go","name":"Pokémon GO","ids":{"igdb":"12515","android":"com.nianticlabs.pokemongo"}}`,
		"dissidia.json":   `{"slug":"dissidia","name":"Dissidia","ids":{"igdb":"1","android":"com.square_enix.android_googleplay.DD"}}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(GamesDir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	for pkg, want := range map[string]string{
		"com.nianticlabs.pokemongo":             "pokemon-go",
		"com.square.enix.android.googleplay.DD": "dissidia",
		"com.example.unknown":                   "",
		"Pokemon GO":                            "",
	} {
		gf, ok := findGameByAndroidPackage(pkg)
		if got := map[bool]string{true: gf.Slug, false: ""}[ok]; got != want {
			t.Errorf("findGameByAndroidPackage(%q) = %q, want %q", pkg, got, want)
		}
	}
}

func TestKeepExactNameMatchesDropsFuzzyHits(t *testing.T) {
	results := []igdbGameResponse{{Name: "Blender Bros"}, {Name: "BLENDER™"}, {Name: "Blender 2"}}
	got := keepExactNameMatches(results, "Blender")
	if len(got) != 1 || got[0].Name != "BLENDER™" {
		t.Fatalf("got %v, want only BLENDER™", got)
	}
	if got := keepExactNameMatches(results[:1], "Blender"); len(got) != 0 {
		t.Fatalf("got %v, want no match", got)
	}
}

func TestEditionInheritsVersionParentSeries(t *testing.T) {
	igdbCache["igdb:20058"] = IGDBGame{ID: 20058, Franchise: "Dynasty Warriors", Franchises: []string{"Dynasty Warriors", "Warriors Orochi"}}
	defer delete(igdbCache, "igdb:20058")

	chosen := igdbGameResponse{ID: 209081, VersionParent: 20058}
	game := IGDBGame{ID: 209081, Name: "Warriors Orochi 3 Ultimate Definitive Edition", Franchise: "Dynasty Warriors", Franchises: []string{"Dynasty Warriors"},
		Genres: []string{"Strategy"}, Developers: []string{"Omega Force"}, Publishers: []string{"Koei Tecmo"}, Tags: []string{"Action"}, ReleaseYear: 2022, CoverImageID: "x"}
	got := enrichFromIGDBParent(chosen, game)
	want := []string{"Dynasty Warriors", "Warriors Orochi"}
	if !reflect.DeepEqual(got.Franchises, want) {
		t.Fatalf("franchises = %v, want %v", got.Franchises, want)
	}
}

func TestAppendUniqueFoldIgnoresAccentsAndCase(t *testing.T) {
	got := appendUniqueFold([]string{"Viva Piñata"}, "Viva Pinata")
	got = appendUniqueFold(got, "viva piñata")
	if !reflect.DeepEqual(got, []string{"Viva Piñata"}) {
		t.Fatalf("got %v, want only Viva Piñata", got)
	}
}

func TestPickBestPlatformMatchPrefersExactNameOverPlatformOnly(t *testing.T) {
	results := []igdbGameResponse{
		{ID: 2271, Name: "Monster Hunter 3 Ultimate", Platforms: []int{igdbAndroidPlatformID}},
		{ID: 69721, Name: "Monster Hunter", Platforms: []int{8}}, // PS2 only
	}
	got := pickBestPlatformMatch(results, "Monster Hunter", igdbAndroidPlatformID)
	if got.ID != 69721 {
		t.Fatalf("picked %d %q, want 69721 Monster Hunter", got.ID, got.Name)
	}
}
