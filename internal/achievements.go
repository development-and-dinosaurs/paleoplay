package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// UnlockedAchievement is a single unlocked achievement with its unlock
// timestamp and global player unlock percentage. Steam fills ID, Rarity and
// Icon. Imported Xbox achievements use "xbox:"-prefixed IDs and carry
// Gamerscore; imported PSN trophies carry Type (bronze/silver/gold/platinum).
// RetroAchievements use "ra:"-prefixed IDs and carry Points and Hardcore.
type UnlockedAchievement struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	UnlockTime  int64   `json:"unlockTime"`
	Rarity      float64 `json:"rarity,omitempty"`
	Icon        string  `json:"icon,omitempty"`
	Gamerscore  int     `json:"gamerscore,omitempty"`
	Type        string  `json:"type,omitempty"`
	Points      int     `json:"points,omitempty"`
	Hardcore    bool    `json:"hardcore,omitempty"`
}

// GameAchievements holds the achievement summary and unlocked history for one
// Steam game in data/achievements.json.
type GameAchievements struct {
	Name                string                `json:"name"`
	Total               int                   `json:"total"`
	UnlockedCount       int                   `json:"unlockedCount"`
	PerfectedAt         int64                 `json:"perfectedAt,omitempty"`
	LastPlaytimeMinutes int                   `json:"lastPlaytimeMinutes"`
	Unlocked            []UnlockedAchievement `json:"unlocked,omitempty"`
}

type detailedAchievementsResponse struct {
	PlayerStats struct {
		Success      bool   `json:"success"`
		GameName     string `json:"gameName"`
		Achievements []struct {
			APIName     string `json:"apiname"`
			Achieved    int    `json:"achieved"`
			UnlockTime  int64  `json:"unlocktime"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"achievements"`
	} `json:"playerstats"`
}

type globalAchievementPercentagesResponse struct {
	AchievementPercentages struct {
		Achievements []struct {
			Name    string  `json:"name"`
			Percent float64 `json:"percent"`
		} `json:"achievements"`
	} `json:"achievementpercentages"`
}

type schemaForGameResponse struct {
	Game struct {
		AvailableGameStats struct {
			Achievements []struct {
				Name string `json:"name"`
				Icon string `json:"icon"`
			} `json:"achievements"`
		} `json:"availableGameStats"`
	} `json:"game"`
}

// FetchAchievementIcons returns a map of achievement API name to its Steam CDN icon URL.
func FetchAchievementIcons(appID string) (map[string]string, error) {
	var resp schemaForGameResponse
	params := url.Values{"appid": {appID}}
	if err := callSteamApi("ISteamUserStats/GetSchemaForGame/v2/", params, &resp); err != nil {
		return nil, err
	}
	out := make(map[string]string, len(resp.Game.AvailableGameStats.Achievements))
	for _, a := range resp.Game.AvailableGameStats.Achievements {
		if a.Name != "" && a.Icon != "" {
			out[a.Name] = a.Icon
		}
	}
	return out, nil
}

// FetchGlobalAchievementRarities returns a map of achievement API name to
// global unlock percentage (0-100, rounded to 1 decimal place).
func FetchGlobalAchievementRarities(appID string) (map[string]float64, error) {
	var resp globalAchievementPercentagesResponse
	params := url.Values{"gameid": {appID}}
	if err := callSteamApi("ISteamUserStats/GetGlobalAchievementPercentagesForApp/v2/", params, &resp); err != nil {
		return nil, err
	}
	out := make(map[string]float64, len(resp.AchievementPercentages.Achievements))
	for _, a := range resp.AchievementPercentages.Achievements {
		out[a.Name] = math.Round(a.Percent*10) / 10
	}
	return out, nil
}

// FetchGameAchievements retrieves a user's unlocked achievements and global
// rarity percentages for a single Steam app. Games without an achievement
// schema return Total=0 without error so callers can cache the result.
func FetchGameAchievements(steamID64, appID, gameName string, playtimeMinutes int) (GameAchievements, error) {
	var resp detailedAchievementsResponse
	params := url.Values{
		"steamid": {steamID64},
		"appid":   {appID},
		"l":       {"english"},
	}
	if err := callSteamApi("ISteamUserStats/GetPlayerAchievements/v1/", params, &resp); err != nil {
		// Steam returns 400 (or 403 for private/delisted schemas) when a game has no achievements.
		if strings.Contains(err.Error(), "status 400") || strings.Contains(err.Error(), "status 403") {
			return GameAchievements{
				Name:                gameName,
				Total:               0,
				LastPlaytimeMinutes: playtimeMinutes,
			}, nil
		}
		return GameAchievements{}, err
	}
	if !resp.PlayerStats.Success {
		return GameAchievements{
			Name:                gameName,
			Total:               0,
			LastPlaytimeMinutes: playtimeMinutes,
		}, nil
	}

	name := gameName
	if name == "" {
		name = resp.PlayerStats.GameName
	}
	total := len(resp.PlayerStats.Achievements)
	var unlocked []UnlockedAchievement
	var latest int64
	for _, a := range resp.PlayerStats.Achievements {
		if a.Achieved != 1 {
			continue
		}
		displayName := a.Name
		if displayName == "" {
			displayName = a.APIName
		}
		if a.UnlockTime > latest {
			latest = a.UnlockTime
		}
		unlocked = append(unlocked, UnlockedAchievement{
			ID:          a.APIName,
			Name:        displayName,
			Description: a.Description,
			UnlockTime:  a.UnlockTime,
		})
	}

	if len(unlocked) > 0 {
		if rarities, err := FetchGlobalAchievementRarities(appID); err == nil {
			for i := range unlocked {
				if r, ok := rarities[unlocked[i].ID]; ok {
					unlocked[i].Rarity = r
				}
			}
		}
		if icons, err := FetchAchievementIcons(appID); err == nil {
			for i := range unlocked {
				if icon, ok := icons[unlocked[i].ID]; ok {
					unlocked[i].Icon = icon
				}
			}
		}
		sort.Slice(unlocked, func(i, j int) bool {
			if unlocked[i].UnlockTime != unlocked[j].UnlockTime {
				return unlocked[i].UnlockTime < unlocked[j].UnlockTime
			}
			return unlocked[i].ID < unlocked[j].ID
		})
	}

	var perfectedAt int64
	if total > 0 && len(unlocked) == total {
		perfectedAt = latest
	}

	return GameAchievements{
		Name:                name,
		Total:               total,
		UnlockedCount:       len(unlocked),
		PerfectedAt:         perfectedAt,
		LastPlaytimeMinutes: playtimeMinutes,
		Unlocked:            unlocked,
	}, nil
}

// SyncAchievements incrementally syncs Steam achievements for all played games
// into outputPath. Games whose playtime_forever has not changed since the last
// sync are skipped unless refresh is true.
func SyncAchievements(outputPath, steamID64 string, games []OwnedGame, refresh bool) (fetched int, skipped int, failed int, err error) {
	store := make(map[string]GameAchievements)
	if raw, readErr := os.ReadFile(outputPath); readErr == nil {
		if unmarshalErr := json.Unmarshal(raw, &store); unmarshalErr != nil {
			return 0, 0, 0, fmt.Errorf("could not parse existing %s: %w", outputPath, unmarshalErr)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return 0, 0, 0, fmt.Errorf("could not read %s: %w", outputPath, readErr)
	}

	var played []OwnedGame
	seen := make(map[int]bool, len(games))
	for _, g := range games {
		if g.TotalPlaytime() > 0 {
			played = append(played, g)
			seen[g.AppID] = true
		}
	}
	// Also include Steam games logged in data/games/*.json that GetOwnedGames
	// omitted (e.g. Steam Family Shared titles, unvetted/delisted free games,
	// or games removed from the account after playing), while skipping hidden games.
	hiddenAppIDs := make(map[int]bool)
	gamesDir := filepath.Join(filepath.Dir(outputPath), "games")
	if loggedGames, loadErr := LoadAllGames(gamesDir); loadErr == nil {
		for _, g := range loggedGames {
			if g.IDs.Steam == "" {
				continue
			}
			appID, convErr := strconv.Atoi(g.IDs.Steam)
			if convErr != nil || appID <= 0 {
				continue
			}
			if g.Hidden {
				hiddenAppIDs[appID] = true
				continue
			}
			if seen[appID] {
				continue
			}
			played = append(played, OwnedGame{
				AppID:           appID,
				Name:            g.Name,
				PlaytimeForever: 0,
			})
			seen[appID] = true
		}
	}
	sort.Slice(played, func(i, j int) bool {
		return played[i].AppID < played[j].AppID
	})

	for _, g := range played {
		if hiddenAppIDs[g.AppID] {
			skipped++
			continue
		}
		id := strconv.Itoa(g.AppID)
		totalPlaytime := g.TotalPlaytime()
		if !refresh && totalPlaytime > 0 {
			if prev, ok := store[id]; ok && prev.LastPlaytimeMinutes == totalPlaytime {
				skipped++
				continue
			}
		}

		ga, fetchErr := FetchGameAchievements(steamID64, id, g.Name, totalPlaytime)
		if fetchErr != nil {
			fmt.Printf("  Skipping achievements for %s (%s): %v\n", g.Name, id, fetchErr)
			failed++
			continue
		}
		store[id] = ga
		fetched++
		if fetched%50 == 0 {
			fmt.Printf("  Synced achievements for %d games so far...\n", fetched)
			if writeErr := writeJSONFile(outputPath, store); writeErr != nil {
				return fetched, skipped, failed, writeErr
			}
		}
	}

	if err := writeJSONFile(outputPath, store); err != nil {
		return fetched, skipped, failed, err
	}
	_, _ = MergeSteamAchievementsIntoGames(GamesDir, store)
	return fetched, skipped, failed, nil
}
