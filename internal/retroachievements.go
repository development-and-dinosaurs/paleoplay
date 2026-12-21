package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// raAchievementPrefix marks RetroAchievements unlocks in game files so
// merges from other platforms leave them alone.
const raAchievementPrefix = "ra:"

var (
	raBaseURL = "https://retroachievements.org"
	// raMinInterval spaces out API calls. RetroAchievements rate limits its
	// API without publishing a number and asks clients to be gentle.
	raMinInterval = 300 * time.Millisecond
	raLastCall    time.Time
	raHTTPClient  = &http.Client{Timeout: 30 * time.Second}
)

// RAClient calls the RetroAchievements Web API for one user.
type RAClient struct {
	User   string
	APIKey string
}

func (c RAClient) call(endpoint string, params url.Values, out any) error {
	if wait := raMinInterval - time.Since(raLastCall); wait > 0 {
		time.Sleep(wait)
	}
	raLastCall = time.Now()

	if params == nil {
		params = url.Values{}
	}
	params.Set("y", c.APIKey)
	u := fmt.Sprintf("%s/API/%s.php?%s", raBaseURL, endpoint, params.Encode())
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("RetroAchievements %s: %w", endpoint, err)
	}
	// RetroAchievements answers Go's default User-Agent with 403.
	req.Header.Set("User-Agent", "paleoplay")
	resp, err := raHTTPClient.Do(req)
	if err != nil {
		// The URL carries the API key; drop it from the error.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("RetroAchievements %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("RetroAchievements %s: %w", endpoint, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("RetroAchievements %s: status %d", endpoint, resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("RetroAchievements %s: could not decode response: %w", endpoint, err)
	}
	return nil
}

// RACompletionEntry is one game from API_GetUserCompletionProgress.
type RACompletionEntry struct {
	GameID                int    `json:"GameID"`
	Title                 string `json:"Title"`
	ConsoleName           string `json:"ConsoleName"`
	MaxPossible           int    `json:"MaxPossible"`
	NumAwarded            int    `json:"NumAwarded"`
	NumAwardedHardcore    int    `json:"NumAwardedHardcore"`
	MostRecentAwardedDate string `json:"MostRecentAwardedDate"`
}

// RARecentGame is one game from API_GetUserRecentlyPlayedGames.
type RARecentGame struct {
	GameID      int    `json:"GameID"`
	Title       string `json:"Title"`
	ConsoleName string `json:"ConsoleName"`
	LastPlayed  string `json:"LastPlayed"`
}

type raGameProgress struct {
	ID                         int    `json:"ID"`
	Title                      string `json:"Title"`
	ConsoleName                string `json:"ConsoleName"`
	NumDistinctPlayers         int    `json:"NumDistinctPlayers"`
	NumDistinctPlayersCasual   int    `json:"NumDistinctPlayersCasual"`
	NumDistinctPlayersHardcore int    `json:"NumDistinctPlayersHardcore"`
	NumAchievements            int    `json:"NumAchievements"`
	UserTotalPlaytime          int    `json:"UserTotalPlaytime"`
	// Achievements is an object keyed by achievement ID; it decodes as an
	// empty array for games without any.
	Achievements json.RawMessage `json:"Achievements"`
}

type raAchievement struct {
	ID                 int    `json:"ID"`
	Title              string `json:"Title"`
	Description        string `json:"Description"`
	Points             int    `json:"Points"`
	BadgeName          string `json:"BadgeName"`
	NumAwarded         int    `json:"NumAwarded"`
	NumAwardedHardcore int    `json:"NumAwardedHardcore"`
	DateEarned         string `json:"DateEarned"`
	DateEarnedHardcore string `json:"DateEarnedHardcore"`
}

// GetCompletionProgress returns every game the user has played with
// RetroAchievements, paging through the API 500 games at a time.
func (c RAClient) GetCompletionProgress() ([]RACompletionEntry, error) {
	var all []RACompletionEntry
	for offset := 0; ; {
		var page struct {
			Count   int                 `json:"Count"`
			Total   int                 `json:"Total"`
			Results []RACompletionEntry `json:"Results"`
		}
		params := url.Values{"u": {c.User}, "c": {"500"}, "o": {strconv.Itoa(offset)}}
		if err := c.call("API_GetUserCompletionProgress", params, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Results...)
		offset += len(page.Results)
		if len(page.Results) == 0 || offset >= page.Total {
			return all, nil
		}
	}
}

// GetRecentlyPlayed returns the user's 50 most recently played games.
func (c RAClient) GetRecentlyPlayed() ([]RARecentGame, error) {
	var games []RARecentGame
	params := url.Values{"u": {c.User}, "c": {"50"}}
	if err := c.call("API_GetUserRecentlyPlayedGames", params, &games); err != nil {
		return nil, err
	}
	return games, nil
}

// RAGameRecord is one game in data/retroachievements.json, keyed by
// RetroAchievements game ID.
type RAGameRecord struct {
	Name          string `json:"name"`
	Console       string `json:"console,omitempty"`
	Total         int    `json:"total"`
	UnlockedCount int    `json:"unlockedCount"`
	PerfectedAt   int64  `json:"perfectedAt,omitempty"`
	// PlaytimeMinutes is RetroAchievements' own count of the user's time in
	// the game (UserTotalPlaytime).
	PlaytimeMinutes int `json:"playtimeMinutes,omitempty"`
	// LastPlayed, NumAwarded and MostRecentAwardedDate are the API's values
	// from the last fetch, kept to tell when a game needs fetching again.
	LastPlayed            string                `json:"lastPlayed,omitempty"`
	NumAwarded            int                   `json:"numAwarded,omitempty"`
	MostRecentAwardedDate string                `json:"mostRecentAwardedDate,omitempty"`
	Unlocked              []UnlockedAchievement `json:"unlocked,omitempty"`
}

// FetchRAGame fetches a user's progress in one game: unlocks with dates,
// points and rarity, plus RetroAchievements' playtime for the user.
func (c RAClient) FetchRAGame(gameID int) (RAGameRecord, error) {
	var resp raGameProgress
	params := url.Values{"g": {strconv.Itoa(gameID)}, "u": {c.User}}
	if err := c.call("API_GetGameInfoAndUserProgress", params, &resp); err != nil {
		return RAGameRecord{}, err
	}
	achievements := make(map[string]raAchievement)
	if len(resp.Achievements) > 0 && resp.Achievements[0] == '{' {
		if err := json.Unmarshal(resp.Achievements, &achievements); err != nil {
			return RAGameRecord{}, fmt.Errorf("could not decode achievements for RetroAchievements game %d: %w", gameID, err)
		}
	}
	players := resp.NumDistinctPlayers
	if players == 0 {
		players = max(resp.NumDistinctPlayersCasual, resp.NumDistinctPlayersHardcore)
	}

	rec := RAGameRecord{
		Name:    resp.Title,
		Console: resp.ConsoleName,
		Total:   max(resp.NumAchievements, len(achievements)),
		// UserTotalPlaytime is in seconds.
		PlaytimeMinutes: (resp.UserTotalPlaytime + 30) / 60,
	}
	var latest int64
	for _, a := range achievements {
		earned := parseRATime(a.DateEarned)
		earnedHardcore := parseRATime(a.DateEarnedHardcore)
		if earned == 0 {
			earned = earnedHardcore
		}
		if earned == 0 {
			continue
		}
		u := UnlockedAchievement{
			ID:          raAchievementPrefix + strconv.Itoa(a.ID),
			Name:        a.Title,
			Description: a.Description,
			UnlockTime:  earned,
			Points:      a.Points,
			Hardcore:    earnedHardcore > 0,
		}
		if a.BadgeName != "" {
			u.Icon = fmt.Sprintf("https://media.retroachievements.org/Badge/%s.png", a.BadgeName)
		}
		if players > 0 {
			u.Rarity = math.Round(float64(a.NumAwarded)/float64(players)*1000) / 10
		}
		rec.Unlocked = append(rec.Unlocked, u)
		latest = max(latest, earned)
	}
	sort.Slice(rec.Unlocked, func(i, j int) bool {
		if rec.Unlocked[i].UnlockTime != rec.Unlocked[j].UnlockTime {
			return rec.Unlocked[i].UnlockTime < rec.Unlocked[j].UnlockTime
		}
		return rec.Unlocked[i].ID < rec.Unlocked[j].ID
	})
	rec.UnlockedCount = len(rec.Unlocked)
	if rec.Total > 0 && rec.UnlockedCount >= rec.Total {
		rec.PerfectedAt = latest
	}
	return rec, nil
}

// parseRATime parses a RetroAchievements "YYYY-MM-DD HH:MM:SS" date (UTC)
// into Unix seconds, or 0 when empty or unparseable.
func parseRATime(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	t, err := time.Parse(retroArchTimeLayout, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// LoadRAStore reads data/retroachievements.json, or returns an empty store.
func LoadRAStore(path string) (map[string]RAGameRecord, error) {
	store := make(map[string]RAGameRecord)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, nil
		}
		return nil, fmt.Errorf("could not read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return nil, fmt.Errorf("could not parse %s: %w", path, err)
	}
	return store, nil
}

// SyncRetroAchievements refreshes store with the user's RetroAchievements
// progress. A game is fetched again only when it is new, its unlock count or
// latest unlock changed, or it appears in recently played with a new
// last-played time (which is when its playtime can have moved), unless
// refresh is true.
func SyncRetroAchievements(c RAClient, store map[string]RAGameRecord, refresh bool) (fetched, skipped, failed int, err error) {
	progress, err := c.GetCompletionProgress()
	if err != nil {
		return 0, 0, 0, err
	}
	recent, err := c.GetRecentlyPlayed()
	if err != nil {
		return 0, 0, 0, err
	}
	lastPlayed := make(map[int]string, len(recent))
	for _, r := range recent {
		lastPlayed[r.GameID] = r.LastPlayed
	}
	// Recently played can list a game the completion list doesn't yet.
	seen := make(map[int]bool, len(progress))
	for _, p := range progress {
		seen[p.GameID] = true
	}
	for _, r := range recent {
		if !seen[r.GameID] {
			progress = append(progress, RACompletionEntry{GameID: r.GameID, Title: r.Title, ConsoleName: r.ConsoleName})
			seen[r.GameID] = true
		}
	}

	for _, p := range progress {
		id := strconv.Itoa(p.GameID)
		prev, known := store[id]
		lp, isRecent := lastPlayed[p.GameID]
		if !refresh && known &&
			prev.NumAwarded == p.NumAwarded &&
			prev.MostRecentAwardedDate == p.MostRecentAwardedDate &&
			(!isRecent || prev.LastPlayed == lp) {
			skipped++
			continue
		}
		rec, fetchErr := c.FetchRAGame(p.GameID)
		if fetchErr != nil {
			fmt.Printf("  Skipping RetroAchievements game %s (%d): %v\n", p.Title, p.GameID, fetchErr)
			failed++
			continue
		}
		if rec.Name == "" {
			rec.Name = p.Title
		}
		if rec.Console == "" {
			rec.Console = p.ConsoleName
		}
		rec.NumAwarded = p.NumAwarded
		rec.MostRecentAwardedDate = p.MostRecentAwardedDate
		rec.LastPlayed = prev.LastPlayed
		if isRecent {
			rec.LastPlayed = lp
		}
		store[id] = rec
		fetched++
	}
	return fetched, skipped, failed, nil
}

// WriteRAStore writes data/retroachievements.json.
func WriteRAStore(path string, store map[string]RAGameRecord) error {
	return writeJSONFile(path, store)
}
