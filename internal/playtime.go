package internal

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
)

// OwnedGame is a single entry returned by Steam's IPlayerService/GetOwnedGames.
type OwnedGame struct {
	AppID           int    `json:"appid"`
	Name            string `json:"name"`
	PlaytimeForever int    `json:"playtime_forever"`
	LastPlayed      int64  `json:"rtime_last_played"`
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
	Name       string `json:"name"`
	Minutes    int    `json:"minutes"`
	LastPlayed int64  `json:"lastPlayed,omitempty"`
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
		"format":                    {"json"},
	}
	if err := callSteamApi("IPlayerService/GetOwnedGames/v1/", params, &resp); err != nil {
		return nil, steamID, err
	}
	return resp.Response.Games, steamID, nil
}

// WritePlaytime writes a deterministic JSON map of played games (>0 minutes)
// keyed by Steam App ID to path, returning the number of games written.
func WritePlaytime(path string, games []OwnedGame) (int, error) {
	entries := make(map[string]PlaytimeEntry)
	for _, g := range games {
		if g.PlaytimeForever <= 0 {
			continue
		}
		entries[strconv.Itoa(g.AppID)] = PlaytimeEntry{
			Name:       g.Name,
			Minutes:    g.PlaytimeForever,
			LastPlayed: g.LastPlayed,
		}
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return 0, fmt.Errorf("could not marshal playtime JSON: %w", err)
	}
	data = append(data, '\n')
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0777); err != nil {
			return 0, fmt.Errorf("could not create %s: %w", dir, err)
		}
	}
	if err := os.WriteFile(path, data, 0666); err != nil {
		return 0, fmt.Errorf("could not write %s: %w", path, err)
	}
	return len(entries), nil
}
