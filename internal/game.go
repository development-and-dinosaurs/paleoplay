package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GamesDir is the directory storing one JSON file per game (data/games/<slug>.json).
const GamesDir = "data/games"

// GameIDs holds external store/database identifiers for a game.
type GameIDs struct {
	Steam    string `json:"steam,omitempty"`
	Nintendo string `json:"nintendo,omitempty"`
	IGDB     string `json:"igdb,omitempty"`
	IGDBSlug string `json:"igdbSlug,omitempty"`
	PSN      string `json:"psn,omitempty"`
	Xbox     string `json:"xbox,omitempty"`
	Android  string `json:"android,omitempty"`
	// RetroAchievements is the RetroAchievements game ID for retro games
	// played through RetroArch.
	RetroAchievements string `json:"retroAchievements,omitempty"`
}

// GamePlaytime holds lifetime playtime totals across platforms.
type GamePlaytime struct {
	Minutes     int            `json:"minutes"`
	DeckMinutes int            `json:"deckMinutes,omitempty"`
	ByPlatform  map[string]int `json:"byPlatform,omitempty"`
}

// GameSession represents one logged day of play (with optional screenshots).
type GameSession struct {
	Date     string   `json:"date"`
	Platform string   `json:"platform,omitempty"`
	Images   []string `json:"images,omitempty"`
	Backfill bool     `json:"backfill,omitempty"`
}

// GameAchievementsRecord stores achievement progress and unlock history for a game.
type GameAchievementsRecord struct {
	Total               int                   `json:"total"`
	UnlockedCount       int                   `json:"unlockedCount"`
	PerfectedAt         int64                 `json:"perfectedAt,omitempty"`
	LastPlaytimeMinutes int                   `json:"lastPlaytimeMinutes,omitempty"`
	Unlocked            []UnlockedAchievement `json:"unlocked,omitempty"`
}

// GameFile is the canonical one-file-per-game JSON schema stored in data/games/<slug>.json.
type GameFile struct {
	Slug        string        `json:"slug"`
	Name        string        `json:"name"`
	IDs         GameIDs       `json:"ids,omitempty"`
	Platforms   []string      `json:"platforms,omitempty"`
	ReleaseYear int           `json:"releaseYear,omitempty"`
	Cover       string        `json:"cover,omitempty"`
	Genres      []string      `json:"genres,omitempty"`
	Developers  []string      `json:"developers,omitempty"`
	Publishers  []string      `json:"publishers,omitempty"`
	Franchises  []string      `json:"franchises,omitempty"`
	Tags        []string      `json:"tags,omitempty"`
	SteamTags   []string      `json:"steamTags,omitempty"`
	Playtime    *GamePlaytime `json:"playtime,omitempty"`
	FirstPlayed string        `json:"firstPlayed,omitempty"`
	LastPlayed  string        `json:"lastPlayed,omitempty"`
	// ApproximateDate marks undated retro games whose first/last played
	// dates are only a year (or a guess); the site shows them as "~YYYY".
	ApproximateDate bool                    `json:"approximateDate,omitempty"`
	Status          string                  `json:"status,omitempty"`
	Rating          int                     `json:"rating,omitempty"`
	Notes           string                  `json:"notes,omitempty"`
	Sessions        []GameSession           `json:"sessions,omitempty"`
	Achievements    *GameAchievementsRecord `json:"achievements,omitempty"`
	Hidden          bool                    `json:"hidden,omitempty"`
	Paleoplay       int                     `json:"paleoplay,omitempty"`
}

// GameFilePath returns data/games/<slug>.json.
func GameFilePath(slug string) string {
	return filepath.Join(GamesDir, slug+".json")
}

// ReadGameFile reads a single game JSON file. Returns os.ErrNotExist if missing.
func ReadGameFile(path string) (GameFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return GameFile{}, err
	}
	var g GameFile
	if err := json.Unmarshal(raw, &g); err != nil {
		return GameFile{}, fmt.Errorf("could not parse %s: %w", path, err)
	}
	return g, nil
}

// WriteGameFile writes g deterministically to data/games/<slug>.json.
func WriteGameFile(g GameFile) error {
	return WriteGameFileTo(GamesDir, g)
}

// WriteGameFileTo writes g deterministically to <dir>/<slug>.json.
func WriteGameFileTo(dir string, g GameFile) error {
	if dir == "" {
		dir = GamesDir
	}
	if g.Slug == "" {
		g.Slug = GameSlug(g.Name)
	}
	if g.Slug == "" {
		return fmt.Errorf("cannot write game with empty slug (%q)", g.Name)
	}
	sort.Slice(g.Sessions, func(i, j int) bool {
		if g.Sessions[i].Date != g.Sessions[j].Date {
			return g.Sessions[i].Date > g.Sessions[j].Date
		}
		return g.Sessions[i].Platform < g.Sessions[j].Platform
	})
	recomputeGameDates(&g)
	return writeJSONFile(filepath.Join(dir, g.Slug+".json"), g)
}

func recomputeGameDates(g *GameFile) {
	for _, s := range g.Sessions {
		if s.Date == "" {
			continue
		}
		if g.FirstPlayed == "" || s.Date < g.FirstPlayed {
			g.FirstPlayed = s.Date
		}
		if g.LastPlayed == "" || s.Date > g.LastPlayed {
			g.LastPlayed = s.Date
		}
	}
	if g.Achievements != nil {
		for _, a := range g.Achievements.Unlocked {
			if a.UnlockTime <= 0 {
				continue
			}
			d := time.Unix(a.UnlockTime, 0).UTC().Format("2006-01-02")
			if g.FirstPlayed == "" || d < g.FirstPlayed {
				g.FirstPlayed = d
			}
			if g.LastPlayed == "" || d > g.LastPlayed {
				g.LastPlayed = d
			}
		}
	}
}

// UpsertPostToGameFile merges a PostData session + metadata into data/games/<slug>.json,
// preserving existing manual fields (status, rating, notes), playtime, achievements,
// and previously recorded sessions.
func UpsertPostToGameFile(post PostData) error {
	slug := GameSlug(post.Game)
	if slug == "" {
		return fmt.Errorf("cannot derive slug for %q", post.Game)
	}
	path := GameFilePath(slug)
	g, err := ReadGameFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		// Before creating a new game file, check if an existing game already
		// shares the same IGDB or Steam ID (e.g. accented IGDB titles like
		// "Pokémon Trading Card Game Pocket" vs canonical "pokemon-tcg-pocket").
		matched := false
		if post.IgdbId != "" || post.SteamId != "" {
			if existing, lErr := LoadAllGames(GamesDir); lErr == nil {
				for _, eg := range existing {
					if (post.IgdbId != "" && eg.IDs.IGDB == post.IgdbId) ||
						(post.SteamId != "" && eg.IDs.Steam == post.SteamId) {
						g = eg
						matched = true
						break
					}
				}
			}
		}
		if !matched {
			g = GameFile{
				Slug: slug,
				Name: post.Game,
			}
		}
	}
	if g.Hidden {
		return nil
	}

	if post.Game != "" {
		g.Name = CleanGameName(post.Game)
	}
	if post.SteamId != "" {
		g.IDs.Steam = post.SteamId
	}
	if post.IgdbId != "" {
		g.IDs.IGDB = post.IgdbId
	}
	if post.IgdbSlug != "" {
		g.IDs.IGDBSlug = post.IgdbSlug
	}
	platform := post.Platform
	if platform == "" && post.SteamId != "" {
		platform = "Steam"
	}
	if platform != "" && !slices.Contains(g.Platforms, platform) {
		g.Platforms = append(g.Platforms, platform)
	}
	if len(post.Genres) > 0 {
		g.Genres = post.Genres
	}
	if len(post.Developers) > 0 {
		g.Developers = post.Developers
	}
	if len(post.Publishers) > 0 {
		g.Publishers = post.Publishers
	}
	if len(post.Franchises) > 0 {
		g.Franchises = post.Franchises
	} else if post.Franchise != "" {
		g.Franchises = []string{post.Franchise}
	}
	if len(post.Tags) > 0 {
		g.Tags = post.Tags
	}
	if post.Cover != "" {
		g.Cover = post.Cover
	}
	if post.ReleaseYear > 0 {
		g.ReleaseYear = post.ReleaseYear
	}
	if post.Paleoplay > g.Paleoplay {
		g.Paleoplay = post.Paleoplay
	}

	if post.Date != "" {
		merged := false
		for i := range g.Sessions {
			if g.Sessions[i].Date == post.Date && (g.Sessions[i].Platform == platform || g.Sessions[i].Platform == "") {
				if g.Sessions[i].Platform == "" {
					g.Sessions[i].Platform = platform
				}
				for _, img := range post.Images {
					if !slices.Contains(g.Sessions[i].Images, img) {
						g.Sessions[i].Images = append(g.Sessions[i].Images, img)
					}
				}
				if len(g.Sessions[i].Images) > 0 {
					g.Sessions[i].Backfill = false
				}
				merged = true
				break
			}
		}
		if !merged {
			g.Sessions = append(g.Sessions, GameSession{
				Date:     post.Date,
				Platform: platform,
				Images:   post.Images,
				Backfill: post.Backfill && len(post.Images) == 0,
			})
		}
	}

	if err := WriteGameFile(g); err != nil {
		return err
	}
	fmt.Printf("  Updated %s\n", GameFilePath(g.Slug))
	return nil
}

// LoadAllGames reads every *.json file in dir (typically data/games).
func LoadAllGames(dir string) ([]GameFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("could not read %s: %w", dir, err)
	}
	var out []GameFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		g, err := ReadGameFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, g)
	}
	return out, nil
}

// MergeSteamPlaytimeIntoGames updates Steam playtime inside existing data/games/*.json
// files without overwriting playtime from other platforms (Android, PSN, Xbox).
func MergeSteamPlaytimeIntoGames(dir string, owned []OwnedGame) (int, error) {
	bySteamID := make(map[string]OwnedGame, len(owned))
	for _, o := range owned {
		if o.TotalPlaytime() > 0 {
			bySteamID[strconv.Itoa(o.AppID)] = o
		}
	}
	games, err := LoadAllGames(dir)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, g := range games {
		if g.Hidden || g.IDs.Steam == "" {
			continue
		}
		o, ok := bySteamID[g.IDs.Steam]
		if !ok {
			continue
		}
		if g.Playtime == nil {
			g.Playtime = &GamePlaytime{}
		}
		if g.Playtime.ByPlatform == nil {
			g.Playtime.ByPlatform = make(map[string]int)
		}
		steamTotal := o.TotalPlaytime()
		if g.Playtime.ByPlatform["Steam"] == steamTotal && g.Playtime.DeckMinutes == o.PlaytimeDeck {
			continue
		}
		g.Playtime.ByPlatform["Steam"] = steamTotal
		g.Playtime.DeckMinutes = o.PlaytimeDeck
		total := 0
		for _, m := range g.Playtime.ByPlatform {
			total += m
		}
		g.Playtime.Minutes = total
		if err := WriteGameFile(g); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// MergeSteamAchievementsIntoGames writes Steam achievements into matching data/games/*.json files.
func MergeSteamAchievementsIntoGames(dir string, store map[string]GameAchievements) (int, error) {
	games, err := LoadAllGames(dir)
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, g := range games {
		if g.Hidden || g.IDs.Steam == "" {
			continue
		}
		ach, ok := store[g.IDs.Steam]
		if !ok || ach.Total == 0 {
			continue
		}
		unlocked := mergeNonSteamUnlocks(ach.Unlocked, g.Achievements)
		g.Achievements = &GameAchievementsRecord{
			Total:               max(ach.Total, len(unlocked)),
			UnlockedCount:       len(unlocked),
			PerfectedAt:         ach.PerfectedAt,
			LastPlaytimeMinutes: ach.LastPlaytimeMinutes,
			Unlocked:            unlocked,
		}
		if err := WriteGameFile(g); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

// isNonSteamUnlock reports whether an unlocked achievement came from another
// platform's import (Xbox achievements have "xbox:" IDs and gamerscore; PSN
// trophies have a grade type; RetroAchievements have "ra:" IDs) rather than
// from the Steam API.
func isNonSteamUnlock(u UnlockedAchievement) bool {
	return strings.HasPrefix(u.ID, "xbox:") || strings.HasPrefix(u.ID, raAchievementPrefix) || u.Gamerscore > 0 || u.Type != ""
}

// mergeNonSteamUnlocks returns the Steam unlocks plus any non-Steam unlocks
// from the existing record whose names Steam doesn't already list, so a game
// played on both Steam and Xbox/PSN keeps its console history when Steam
// achievements are re-synced.
func mergeNonSteamUnlocks(steam []UnlockedAchievement, existing *GameAchievementsRecord) []UnlockedAchievement {
	if existing == nil {
		return steam
	}
	seen := make(map[string]bool, len(steam))
	for _, u := range steam {
		seen[strings.ToLower(u.Name)] = true
	}
	var extra []UnlockedAchievement
	for _, u := range existing.Unlocked {
		if !isNonSteamUnlock(u) || seen[strings.ToLower(u.Name)] {
			continue
		}
		seen[strings.ToLower(u.Name)] = true
		extra = append(extra, u)
	}
	if len(extra) == 0 {
		return steam
	}
	out := make([]UnlockedAchievement, 0, len(extra)+len(steam))
	out = append(out, extra...)
	return append(out, steam...)
}
