package internal

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// BackfillTarget represents a Steam game to backfill into content/posts/.
type BackfillTarget struct {
	SteamID    string
	Name       string
	Date       string // Optional YYYY-MM-DD override
	Minutes    int
	LastPlayed int64
}

type playerAchievementsResponse struct {
	PlayerStats struct {
		Success      bool `json:"success"`
		Achievements []struct {
			Achieved   int   `json:"achieved"`
			UnlockTime int64 `json:"unlocktime"`
		} `json:"achievements"`
	} `json:"playerstats"`
}

// LatestAchievementTime returns the latest Unix unlock timestamp among all
// unlocked achievements for the given Steam user and app ID, or 0 if the game
// has no achievements or none are unlocked.
func LatestAchievementTime(steamID64, appID string) (int64, error) {
	if steamID64 == "" || appID == "" {
		return 0, nil
	}
	var resp playerAchievementsResponse
	params := url.Values{
		"steamid": {steamID64},
		"appid":   {appID},
	}
	if err := callSteamApi("ISteamUserStats/GetPlayerAchievements/v1/", params, &resp); err != nil {
		// Steam returns HTTP 400 when a game has no achievement schema; treat as 0.
		if strings.Contains(err.Error(), "status 400") {
			return 0, nil
		}
		return 0, err
	}
	if !resp.PlayerStats.Success {
		return 0, nil
	}
	var latest int64
	for _, a := range resp.PlayerStats.Achievements {
		if a.Achieved == 1 && a.UnlockTime > latest {
			latest = a.UnlockTime
		}
	}
	return latest, nil
}

// ResolveBackfillDate picks the best play date for a backfilled game in
// priority order: explicit CSV date -> Steam rtime_last_played -> latest
// unlocked Steam achievement -> fallbackDate.
func ResolveBackfillDate(explicitDate string, lastPlayed int64, steamID64, appID, fallbackDate string) (string, string) {
	if explicitDate != "" {
		return explicitDate, "csv"
	}
	if lastPlayed > 0 {
		return time.Unix(lastPlayed, 0).UTC().Format("2006-01-02"), "last_played"
	}
	if steamID64 != "" {
		if ts, err := LatestAchievementTime(steamID64, appID); err == nil && ts > 0 {
			return time.Unix(ts, 0).UTC().Format("2006-01-02"), "achievement"
		}
	}
	if fallbackDate != "" {
		return fallbackDate, "fallback"
	}
	return "", ""
}

// ExistingSteamIDs scans data/games/ (and legacy postsDir if present) and
// returns the set of Steam App IDs that already exist in the gamelog.
func ExistingSteamIDs(postsDir string) (map[string]bool, error) {
	existing := make(map[string]bool)
	if games, err := LoadAllGames(GamesDir); err == nil {
		for _, g := range games {
			if g.IDs.Steam != "" {
				existing[strings.TrimSpace(g.IDs.Steam)] = true
			}
		}
	}
	entries, err := os.ReadDir(postsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return existing, nil
		}
		return nil, fmt.Errorf("could not read %s: %w", postsDir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(postsDir, entry.Name()))
		if err != nil {
			continue
		}
		var p PostData
		if err := yaml.Unmarshal(contents, &p); err != nil {
			continue
		}
		if p.SteamId != "" {
			existing[strings.TrimSpace(p.SteamId)] = true
		}
	}
	return existing, nil
}

// ParseBackfillCSV parses a CSV file with columns "steamId[,date]" (ignoring
// blank lines, # comments, and an optional header row).
func ParseBackfillCSV(path string) ([]BackfillTarget, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("could not open %s: %w", path, err)
	}
	defer f.Close()

	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	reader.Comment = '#'
	reader.TrimLeadingSpace = true

	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("could not parse CSV %s: %w", path, err)
	}

	var targets []BackfillTarget
	for i, rec := range records {
		if len(rec) == 0 {
			continue
		}
		id := strings.TrimSpace(rec[0])
		if id == "" {
			continue
		}
		// Skip header row if present.
		if i == 0 && (strings.EqualFold(id, "steamid") || strings.EqualFold(id, "steam_id") || strings.EqualFold(id, "appid")) {
			continue
		}
		date := ""
		if len(rec) > 1 {
			date = strings.TrimSpace(rec[1])
		}
		targets = append(targets, BackfillTarget{
			SteamID: id,
			Date:    date,
		})
	}
	return targets, nil
}
