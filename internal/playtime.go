package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// OwnedGame is a single entry returned by Steam's IPlayerService/GetOwnedGames.
type OwnedGame struct {
	AppID                int    `json:"appid"`
	Name                 string `json:"name"`
	PlaytimeForever      int    `json:"playtime_forever"`
	PlaytimeDeck         int    `json:"playtime_deck_forever"`
	PlaytimeDisconnected int    `json:"playtime_disconnected"`
	LastPlayed           int64  `json:"rtime_last_played"`
}

// TotalPlaytime returns combined online and offline (disconnected) Steam playtime
// in minutes. Steam tracks offline play separately in playtime_disconnected and
// does not include it in playtime_forever.
func (g OwnedGame) TotalPlaytime() int {
	return g.PlaytimeForever + g.PlaytimeDisconnected
}

type ownedGamesResponse struct {
	Response struct {
		GameCount int         `json:"game_count"`
		Games     []OwnedGame `json:"games"`
	} `json:"response"`
}

// PlaytimeEntry is the normalized per-game playtime record written to
// data/playtime.json for consumption by the frontend.
type PlaytimeEntry struct {
	Name                string `json:"name"`
	Minutes             int    `json:"minutes"`
	DeckMinutes         int    `json:"deckMinutes,omitempty"`
	DisconnectedMinutes int    `json:"disconnectedMinutes,omitempty"`
	LastPlayed          int64  `json:"lastPlayed,omitempty"`
}

// PlaytimeDelta records the minutes played for a single game on a single day
// in data/playtime-YYYY.json.
type PlaytimeDelta struct {
	Minutes     int `json:"minutes"`
	DeckMinutes int `json:"deckMinutes,omitempty"`
}

// GetOwnedGames fetches the full Steam library (including played free games)
// for the given Steam user or 64-bit Steam ID, returning both the games list
// and the resolved 64-bit Steam ID.
func GetOwnedGames(user string) ([]OwnedGame, string, error) {
	steamID, err := ResolveSteamId(user)
	if err != nil {
		return nil, "", err
	}
	var resp ownedGamesResponse
	params := url.Values{
		"steamid":                   {steamID},
		"include_appinfo":           {"1"},
		"include_played_free_games": {"1"},
		"include_free_sub":          {"1"},
		"skip_unvetted_apps":        {"0"},
		"format":                    {"json"},
	}
	if err := callSteamApi("IPlayerService/GetOwnedGames/v1/", params, &resp); err != nil {
		return nil, steamID, err
	}
	return withoutRetroArch(resp.Response.Games), steamID, nil
}

// WritePlaytime writes a deterministic JSON map of played games (>0 minutes)
// keyed by Steam App ID to path, returning the number of games written.
func WritePlaytime(path string, games []OwnedGame) (int, error) {
	entries := make(map[string]PlaytimeEntry)
	for _, g := range games {
		total := g.TotalPlaytime()
		if total <= 0 {
			continue
		}
		entries[strconv.Itoa(g.AppID)] = PlaytimeEntry{
			Name:                g.Name,
			Minutes:             total,
			DeckMinutes:         g.PlaytimeDeck,
			DisconnectedMinutes: g.PlaytimeDisconnected,
			LastPlayed:          g.LastPlayed,
		}
	}
	if err := writeJSONFile(path, entries); err != nil {
		return 0, err
	}
	return len(entries), nil
}

// SyncPlaytime diffs games against any existing snapshot at snapshotPath,
// merges positive playtime deltas into <dir>/playtime-YYYY.json for date,
// and updates snapshotPath with the new lifetime totals. On the first run
// (when snapshotPath does not exist yet), no deltas are recorded so lifetime
// history is not attributed to a single day.
func SyncPlaytime(snapshotPath string, games []OwnedGame, date time.Time) (written int, deltaGames int, deltaMinutes int, err error) {
	prev := make(map[string]PlaytimeEntry)
	hadPrev := false
	if raw, readErr := os.ReadFile(snapshotPath); readErr == nil {
		if unmarshalErr := json.Unmarshal(raw, &prev); unmarshalErr != nil {
			return 0, 0, 0, fmt.Errorf("could not parse existing %s: %w", snapshotPath, unmarshalErr)
		}
		hadPrev = true
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return 0, 0, 0, fmt.Errorf("could not read %s: %w", snapshotPath, readErr)
	}

	if hadPrev {
		// Detect whether the previous snapshot already included disconnected
		// playtime. On the first run migrating from an older snapshot that only
		// tracked playtime_forever, avoid dumping historical playtime_disconnected
		// totals onto today's daily log.
		hadDisconnected := false
		for _, e := range prev {
			if e.DisconnectedMinutes > 0 {
				hadDisconnected = true
				break
			}
		}

		utc := date.UTC()
		// Group deltas by target year -> dayKey -> appID so sessions played the
		// previous evening (before the morning cron runs) land on the day they
		// were actually played, even across a Dec 31 -> Jan 1 year boundary.
		byYearDay := make(map[int]map[string]map[string]PlaytimeDelta)
		for _, g := range games {
			total := g.TotalPlaytime()
			if total <= 0 {
				continue
			}
			id := strconv.Itoa(g.AppID)
			old, existed := prev[id]
			if !existed {
				// Avoid attributing lifetime playtime to today when a historical game
				// appears in the snapshot for the first time (e.g. newly visible free
				// or unvetted apps). Only record it as today's delta if it was actually
				// played on or after the previous UTC day and within a single day (<=24h).
				if total > 1440 {
					continue
				}
				if g.LastPlayed > 0 {
					lastDay := time.Unix(g.LastPlayed, 0).UTC().Format("2006-01-02")
					prevDay := utc.AddDate(0, 0, -1).Format("2006-01-02")
					if lastDay < prevDay {
						continue
					}
				}
			}
			var dMin int
			if existed && !hadDisconnected && g.PlaytimeDisconnected > 0 {
				dMin = g.PlaytimeForever - old.Minutes
			} else {
				dMin = total - old.Minutes
			}
			dDeck := g.PlaytimeDeck - old.DeckMinutes
			if dMin < 0 {
				dMin = 0
			}
			if dDeck < 0 {
				dDeck = 0
			}
			if dMin > 0 || dDeck > 0 {
				target := utc
				if g.LastPlayed > 0 {
					lp := time.Unix(g.LastPlayed, 0).UTC()
					// Use Steam's lastPlayed timestamp when it isn't in the future and
					// isn't older than 7 days (guards against stale timestamps on offline syncs).
					if !lp.After(utc) && !lp.Before(utc.AddDate(0, 0, -7)) {
						target = lp
					}
				}
				yr := target.Year()
				dayKey := target.Format("2006-01-02")
				if byYearDay[yr] == nil {
					byYearDay[yr] = make(map[string]map[string]PlaytimeDelta)
				}
				if byYearDay[yr][dayKey] == nil {
					byYearDay[yr][dayKey] = make(map[string]PlaytimeDelta)
				}
				byYearDay[yr][dayKey][id] = PlaytimeDelta{
					Minutes:     dMin,
					DeckMinutes: dDeck,
				}
				deltaGames++
				deltaMinutes += dMin
			}
		}

		for yr, days := range byYearDay {
			yearPath := filepath.Join(filepath.Dir(snapshotPath), fmt.Sprintf("playtime-%d.json", yr))

			yearLog := make(map[string]map[string]PlaytimeDelta)
			if raw, readErr := os.ReadFile(yearPath); readErr == nil {
				if unmarshalErr := json.Unmarshal(raw, &yearLog); unmarshalErr != nil {
					return 0, 0, 0, fmt.Errorf("could not parse %s: %w", yearPath, unmarshalErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return 0, 0, 0, fmt.Errorf("could not read %s: %w", yearPath, readErr)
			}

			for dayKey, dayDeltas := range days {
				if yearLog[dayKey] == nil {
					yearLog[dayKey] = make(map[string]PlaytimeDelta)
				}
				for id, d := range dayDeltas {
					cur := yearLog[dayKey][id]
					cur.Minutes += d.Minutes
					cur.DeckMinutes += d.DeckMinutes
					yearLog[dayKey][id] = cur
				}
			}
			if err := writeJSONFile(yearPath, yearLog); err != nil {
				return 0, 0, 0, err
			}
		}
	}

	written, err = WritePlaytime(snapshotPath, games)
	return written, deltaGames, deltaMinutes, err
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("could not marshal JSON for %s: %w", path, err)
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0777); err != nil {
			return fmt.Errorf("could not create %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, data, 0666); err != nil {
		return fmt.Errorf("could not write %s: %w", path, err)
	}
	return nil
}

// withoutRetroArch drops RetroArch's Steam app from a library listing. Its
// time belongs to the games played in it, which the retroarch command
// credits, so Steam playtime, daily deltas and game files never count it.
func withoutRetroArch(games []OwnedGame) []OwnedGame {
	return slices.DeleteFunc(games, func(g OwnedGame) bool { return strconv.Itoa(g.AppID) == RetroArchSteamAppID })
}
