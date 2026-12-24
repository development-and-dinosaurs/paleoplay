package internal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	igdbAndroidPlatformID   = 34
	igdbPCPlatformID        = 6
	igdbSteamExternalSource = 1
	igdbFields              = "fields name,slug,platforms,genres.name,themes.name,game_modes.name,player_perspectives.name,franchise.name,franchises.name,collections.name,involved_companies.developer,involved_companies.publisher,involved_companies.company.name,cover.image_id,first_release_date,version_parent,parent_game,game_type;"
)

var (
	// ErrIGDBNotFound means IGDB returned no matching game for the query.
	ErrIGDBNotFound = errors.New("game not found on IGDB")

	twitchTokenURL       = "https://id.twitch.tv/oauth2/token"
	igdbGamesURL         = "https://api.igdb.com/v4/games"
	igdbExternalGamesURL = "https://api.igdb.com/v4/external_games"

	igdbClientID     string
	igdbClientSecret string
	igdbAccessToken  string

	igdbMu            sync.Mutex
	igdbNextRequestAt time.Time
	igdbCache         = make(map[string]IGDBGame)
	igdbMissCache     = make(map[string]error)
)

// InitIGDB configures the Twitch/IGDB credentials for subsequent lookups.
func InitIGDB(clientID, clientSecret string) {
	igdbClientID = clientID
	igdbClientSecret = clientSecret
	igdbAccessToken = ""
	igdbCache = make(map[string]IGDBGame)
	igdbMissCache = make(map[string]error)
}

// IGDBConfigured reports whether Twitch/IGDB credentials have been configured.
func IGDBConfigured() bool {
	return igdbClientID != "" && igdbClientSecret != ""
}

type twitchTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

type igdbNamed struct {
	Name string `json:"name"`
}

type igdbCover struct {
	ImageID string `json:"image_id"`
}

type igdbInvolvedCompany struct {
	Developer bool      `json:"developer"`
	Publisher bool      `json:"publisher"`
	Company   igdbNamed `json:"company"`
}

type igdbGameResponse struct {
	ID                 int                   `json:"id"`
	Name               string                `json:"name"`
	Slug               string                `json:"slug"`
	Platforms          []int                 `json:"platforms"`
	Genres             []igdbNamed           `json:"genres"`
	Themes             []igdbNamed           `json:"themes"`
	GameModes          []igdbNamed           `json:"game_modes"`
	PlayerPerspectives []igdbNamed           `json:"player_perspectives"`
	Franchise          *igdbNamed            `json:"franchise"`
	Franchises         []igdbNamed           `json:"franchises"`
	Collections        []igdbNamed           `json:"collections"`
	GameType           int                   `json:"game_type"`
	InvolvedCompanies  []igdbInvolvedCompany `json:"involved_companies"`
	Cover              *igdbCover            `json:"cover"`
	FirstReleaseDate   int64                 `json:"first_release_date"`
	VersionParent      int                   `json:"version_parent"`
	ParentGame         int                   `json:"parent_game"`
}

type igdbExternalGameResponse struct {
	Game int `json:"game"`
}

// IGDBGame holds the normalized metadata fetched from IGDB.
type IGDBGame struct {
	ID           int
	Name         string
	Slug         string
	Genres       []string
	Developers   []string
	Publishers   []string
	Franchise    string
	Franchises   []string
	Tags         []string
	CoverImageID string
	ReleaseYear  int
}

func ensureIGDBToken() (string, error) {
	if igdbAccessToken != "" {
		return igdbAccessToken, nil
	}
	form := url.Values{}
	form.Set("client_id", igdbClientID)
	form.Set("client_secret", igdbClientSecret)
	form.Set("grant_type", "client_credentials")

	resp, err := httpClient.PostForm(twitchTokenURL, form)
	if err != nil {
		return "", fmt.Errorf("could not authenticate with Twitch for IGDB: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("Twitch OAuth returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var tokenResp twitchTokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return "", fmt.Errorf("could not decode Twitch OAuth response: %w", err)
	}
	if tokenResp.AccessToken == "" {
		return "", errors.New("Twitch OAuth response contained no access_token")
	}
	igdbAccessToken = tokenResp.AccessToken
	return igdbAccessToken, nil
}

func waitForIGDBTurn() {
	igdbMu.Lock()
	wait := time.Until(igdbNextRequestAt)
	if wait < 0 {
		wait = 0
	}
	// IGDB allows 4 requests/sec; 300ms keeps us comfortably under the limit.
	igdbNextRequestAt = time.Now().Add(wait + 300*time.Millisecond)
	igdbMu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
}

func queryIGDB(endpoint, apicalypse string, out any) error {
	token, err := ensureIGDBToken()
	if err != nil {
		return err
	}

	waitForIGDBTurn()
	req, err := http.NewRequest("POST", endpoint, bytes.NewBufferString(apicalypse))
	if err != nil {
		return err
	}
	req.Header.Set("Client-ID", igdbClientID)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")

	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("could not query IGDB: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("IGDB returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("could not decode IGDB response: %w", err)
	}
	return nil
}

// GetIGDBGame looks up a game on IGDB by name, or by explicit ID when query
// starts with "igdb:" (e.g. "igdb:12345").
func GetIGDBGame(query string) (IGDBGame, error) {
	if cached, ok := igdbCache[query]; ok {
		return cached, nil
	}
	if missErr, ok := igdbMissCache[query]; ok {
		return IGDBGame{}, missErr
	}

	var apicalypse string
	var searchName string

	if strings.HasPrefix(strings.ToLower(query), "igdb:") {
		idStr := strings.TrimSpace(query[5:])
		id, err := strconv.Atoi(idStr)
		if err != nil {
			return IGDBGame{}, fmt.Errorf("invalid IGDB override %q: %w", query, err)
		}
		apicalypse = fmt.Sprintf("%s where id = %d; limit 1;", igdbFields, id)
	} else {
		searchName = query
		escaped := strings.ReplaceAll(query, `"`, `\"`)
		apicalypse = fmt.Sprintf(`search "%s"; %s limit 10;`, escaped, igdbFields)
	}

	var results []igdbGameResponse
	if err := queryIGDB(igdbGamesURL, apicalypse, &results); err != nil {
		return IGDBGame{}, fmt.Errorf("IGDB lookup for %q: %w", query, err)
	}
	if len(results) == 0 {
		err := fmt.Errorf("%q: %w", query, ErrIGDBNotFound)
		igdbMissCache[query] = err
		return IGDBGame{}, err
	}

	chosen := pickBestPlatformMatch(results, searchName, igdbAndroidPlatformID)
	chosen = preferNamedParent(chosen, searchName)
	game := enrichFromIGDBParent(chosen, normalizeIGDBGame(chosen))
	igdbCache[query] = game
	return game, nil
}

// preferNamedParent swaps a child entry (a season, DLC or edition) for its parent
// when the parent's name is exactly what was searched. IGDB's search can rank
// the children above the base game, or leave the base game out altogether:
// "Pokémon GO" returns only seasons such as "Pokémon Go: Hidden Gems".
func preferNamedParent(chosen igdbGameResponse, searchName string) igdbGameResponse {
	if searchName == "" || strings.EqualFold(chosen.Name, searchName) {
		return chosen
	}
	for _, parentID := range []int{chosen.VersionParent, chosen.ParentGame} {
		if parentID == 0 || parentID == chosen.ID {
			continue
		}
		var results []igdbGameResponse
		q := fmt.Sprintf("%s where id = %d; limit 1;", igdbFields, parentID)
		if err := queryIGDB(igdbGamesURL, q, &results); err != nil || len(results) == 0 {
			continue
		}
		if strings.EqualFold(results[0].Name, searchName) {
			return results[0]
		}
	}
	return chosen
}

// GetIGDBGameBySteamID looks up a game on IGDB using its exact Steam App ID via
// the external_games endpoint, falling back to a title search when not linked.
func GetIGDBGameBySteamID(steamID, fallbackName string) (IGDBGame, error) {
	cacheKey := "steam:" + steamID
	if cached, ok := igdbCache[cacheKey]; ok {
		return cached, nil
	}
	if missErr, ok := igdbMissCache[cacheKey]; ok {
		return IGDBGame{}, missErr
	}

	var extResults []igdbExternalGameResponse
	extQuery := fmt.Sprintf(`fields game; where external_game_source = %d & uid = "%s"; limit 5;`, igdbSteamExternalSource, steamID)
	if err := queryIGDB(igdbExternalGamesURL, extQuery, &extResults); err != nil {
		return IGDBGame{}, fmt.Errorf("IGDB external_games lookup for steamId %s: %w", steamID, err)
	}

	var gameIDs []string
	for _, e := range extResults {
		if e.Game > 0 {
			idStr := strconv.Itoa(e.Game)
			if !slices.Contains(gameIDs, idStr) {
				gameIDs = append(gameIDs, idStr)
			}
		}
	}

	var results []igdbGameResponse
	if len(gameIDs) > 0 {
		q := fmt.Sprintf("%s where id = (%s); limit %d;", igdbFields, strings.Join(gameIDs, ","), len(gameIDs))
		if err := queryIGDB(igdbGamesURL, q, &results); err != nil {
			return IGDBGame{}, fmt.Errorf("IGDB lookup for steamId %s: %w", steamID, err)
		}
	} else if fallbackName != "" {
		escaped := strings.ReplaceAll(fallbackName, `"`, `\"`)
		q := fmt.Sprintf(`search "%s"; %s limit 10;`, escaped, igdbFields)
		if err := queryIGDB(igdbGamesURL, q, &results); err != nil {
			return IGDBGame{}, fmt.Errorf("IGDB fallback search for %q: %w", fallbackName, err)
		}
		// IGDB has no Steam mapping for this app, so the search is only a
		// guess: keep results whose name matches exactly (ignoring case and
		// punctuation) rather than adopting the top hit ("Blender" was
		// matched to "Blender Bros").
		results = keepExactNameMatches(results, fallbackName)
	}

	if len(results) == 0 {
		err := fmt.Errorf("steamId %s (%q): %w", steamID, fallbackName, ErrIGDBNotFound)
		igdbMissCache[cacheKey] = err
		return IGDBGame{}, err
	}

	chosen := pickBestPlatformMatch(results, fallbackName, igdbPCPlatformID)
	game := enrichFromIGDBParent(chosen, normalizeIGDBGame(chosen))
	igdbCache[cacheKey] = game
	return game, nil
}

// keepExactNameMatches returns the results whose name has the same slug as name.
func keepExactNameMatches(results []igdbGameResponse, name string) []igdbGameResponse {
	want := GameSlug(name)
	var out []igdbGameResponse
	for _, r := range results {
		if GameSlug(r.Name) == want {
			out = append(out, r)
		}
	}
	return out
}

// pickBestPlatformMatch prefers games that match the search name and list the
// target platform ID, falling back gracefully when IGDB omits the platform.
// Names match by slug, so accents and punctuation don't matter: "Pokemon: Red
// Version" matches "Pokémon Red Version" rather than a romhack IGDB ranks
// above it.
func pickBestPlatformMatch(results []igdbGameResponse, searchName string, platformID int) igdbGameResponse {
	if searchName == "" || len(results) == 1 {
		return results[0]
	}
	want := GameSlug(searchName)
	for _, r := range results {
		if GameSlug(r.Name) == want && slices.Contains(r.Platforms, platformID) {
			return r
		}
	}
	for _, r := range results {
		if GameSlug(r.Name) == want {
			return r
		}
	}
	for _, r := range results {
		if slices.Contains(r.Platforms, platformID) {
			return r
		}
	}
	return results[0]
}

var companyDivisionRules = []struct {
	pattern *regexp.Regexp
	parent  string
}{
	{
		pattern: regexp.MustCompile(`(?i)^Square Enix (Business Division|Creative Business Unit|Creative Studio|Product Development Division|\d+(st|nd|rd|th) Production Department)\b`),
		parent:  "Square Enix",
	},
	{
		pattern: regexp.MustCompile(`(?i)^Nintendo (EPD|EAD|Entertainment Planning & Development|Entertainment Analysis & Development)\b`),
		parent:  "Nintendo",
	},
	{
		pattern: regexp.MustCompile(`(?i)^Capcom (Production Studio|Development Division)\b`),
		parent:  "Capcom",
	},
	{
		pattern: regexp.MustCompile(`(?i)^Sega Corporation$`),
		parent:  "Sega",
	},
}

// NormalizeCompanyName collapses anonymous numbered internal divisions (e.g.
// "Square Enix Business Division 3", "Nintendo EPD Production Group No. 8")
// into their parent studio while leaving distinct named studios untouched.
func NormalizeCompanyName(name string) string {
	trimmed := strings.TrimSpace(name)
	for _, rule := range companyDivisionRules {
		if rule.pattern.MatchString(trimmed) {
			return rule.parent
		}
	}
	return trimmed
}

func normalizeIGDBGame(r igdbGameResponse) IGDBGame {
	genres := make([]string, 0, len(r.Genres))
	for _, g := range r.Genres {
		if g.Name != "" {
			genres = append(genres, g.Name)
		}
	}

	tags := make([]string, 0, len(r.Themes)+len(r.GameModes)+len(r.PlayerPerspectives))
	for _, list := range [][]igdbNamed{r.Themes, r.GameModes, r.PlayerPerspectives} {
		for _, item := range list {
			if item.Name != "" && !slices.Contains(tags, item.Name) {
				tags = append(tags, item.Name)
			}
		}
	}

	var developers, publishers []string
	for _, ic := range r.InvolvedCompanies {
		if ic.Company.Name == "" {
			continue
		}
		company := NormalizeCompanyName(ic.Company.Name)
		if ic.Developer && !slices.Contains(developers, company) {
			developers = append(developers, company)
		}
		if ic.Publisher && !slices.Contains(publishers, company) {
			publishers = append(publishers, company)
		}
	}

	var franchises []string
	if r.Franchise != nil {
		franchises = appendUniqueFold(franchises, r.Franchise.Name)
	}
	for _, fr := range r.Franchises {
		franchises = appendUniqueFold(franchises, fr.Name)
	}
	// IGDB tags every guest/cameo IP into the plural `franchises` field for
	// crossovers (e.g. Smash Bros., Mario Kart, LEGO Dimensions). Keep up to
	// 3 franchises so dual-IP titles (e.g. LEGO Jurassic World, Mario + Rabbids)
	// stay intact, and collapse larger crossover dumps to the single primary
	// `franchise` or IGDB `collections` (game series).
	const maxCrossoverFranchises = 3
	const igdbGameTypeBundle = 3
	// Bundles (compilations such as a Mega Drive collection) genuinely
	// contain every franchise IGDB lists, so the crossover cap doesn't apply.
	if len(franchises) > maxCrossoverFranchises && r.GameType != igdbGameTypeBundle {
		franchises = nil
		if r.Franchise != nil && r.Franchise.Name != "" {
			franchises = []string{r.Franchise.Name}
		} else {
			for _, col := range r.Collections {
				franchises = appendUniqueFold(franchises, col.Name)
			}
		}
	} else {
		// Merge IGDB `collections` (parent series like "Science Adventure" on
		// Steins;Gate) so multi-collection games aren't truncated to just the
		// primary franchise.
		for _, col := range r.Collections {
			franchises = appendUniqueFold(franchises, col.Name)
		}
	}
	franchise := ""
	if len(franchises) > 0 {
		franchise = franchises[0]
	}

	coverImageID := ""
	if r.Cover != nil {
		coverImageID = r.Cover.ImageID
	}
	releaseYear := 0
	if r.FirstReleaseDate > 0 {
		releaseYear = time.Unix(r.FirstReleaseDate, 0).UTC().Year()
	}

	return IGDBGame{
		ID:           r.ID,
		Name:         r.Name,
		Slug:         r.Slug,
		Genres:       genres,
		Developers:   developers,
		Publishers:   publishers,
		Franchise:    franchise,
		Franchises:   franchises,
		Tags:         tags,
		CoverImageID: coverImageID,
		ReleaseYear:  releaseYear,
	}
}

func needsIGDBFallback(g IGDBGame) bool {
	return len(g.Genres) == 0 ||
		len(g.Developers) == 0 ||
		len(g.Publishers) == 0 ||
		g.Franchise == "" ||
		len(g.Tags) == 0 ||
		g.CoverImageID == "" ||
		g.ReleaseYear == 0
}

func mergeIGDBFallback(base, fallback IGDBGame) IGDBGame {
	if len(base.Genres) == 0 {
		base.Genres = fallback.Genres
	}
	if len(base.Developers) == 0 {
		base.Developers = fallback.Developers
	}
	if len(base.Publishers) == 0 {
		base.Publishers = fallback.Publishers
	}
	if len(base.Franchises) == 0 {
		base.Franchises = fallback.Franchises
	}
	if base.Franchise == "" {
		base.Franchise = fallback.Franchise
	}
	if len(base.Tags) == 0 {
		base.Tags = fallback.Tags
	}
	if base.CoverImageID == "" {
		base.CoverImageID = fallback.CoverImageID
	}
	if base.ReleaseYear == 0 {
		base.ReleaseYear = fallback.ReleaseYear
	}
	return base
}

// enrichFromIGDBParent fills any missing metadata on a port/remaster/edition
// record from its version_parent (first) or parent_game before callers fall
// back to Steam.
func enrichFromIGDBParent(chosen igdbGameResponse, game IGDBGame) IGDBGame {
	// An edition (remaster, definitive/GOTY edition) is the same game as its
	// version parent, so it belongs to the same franchises and series even
	// when IGDB only lists the parent in them (e.g. Warriors Orochi 3
	// Ultimate - Definitive Edition is missing from the "Warriors Orochi"
	// collection that holds Warriors Orochi 3 Ultimate).
	if chosen.VersionParent != 0 && chosen.VersionParent != chosen.ID {
		if parentGame, ok := fetchIGDBParent(chosen.VersionParent); ok {
			for _, fr := range parentGame.Franchises {
				game.Franchises = appendUniqueFold(game.Franchises, fr)
			}
			if game.Franchise == "" && len(game.Franchises) > 0 {
				game.Franchise = game.Franchises[0]
			}
		}
	}
	if !needsIGDBFallback(game) {
		return game
	}
	seen := []int{0, chosen.ID}
	for _, parentID := range []int{chosen.VersionParent, chosen.ParentGame} {
		if slices.Contains(seen, parentID) {
			continue
		}
		seen = append(seen, parentID)

		parentGame, ok := fetchIGDBParent(parentID)
		if !ok {
			continue
		}
		game = mergeIGDBFallback(game, parentGame)
		if !needsIGDBFallback(game) {
			break
		}
	}
	return game
}

// appendUniqueFold appends name unless it is empty or already present. Names
// match by slug, so case, accents and punctuation are ignored: IGDB lists the
// franchise "Viva Piñata" and the collection "Viva Pinata" on the same games.
func appendUniqueFold(list []string, name string) []string {
	if name == "" {
		return list
	}
	for _, existing := range list {
		if GameSlug(existing) == GameSlug(name) {
			return list
		}
	}
	return append(list, name)
}

// fetchIGDBParent loads (and caches) a parent or version-parent game by ID.
func fetchIGDBParent(parentID int) (IGDBGame, bool) {
	cacheKey := fmt.Sprintf("igdb:%d", parentID)
	if parentGame, ok := igdbCache[cacheKey]; ok {
		return parentGame, true
	}
	var results []igdbGameResponse
	q := fmt.Sprintf("%s where id = %d; limit 1;", igdbFields, parentID)
	if err := queryIGDB(igdbGamesURL, q, &results); err != nil || len(results) == 0 {
		return IGDBGame{}, false
	}
	parentGame := normalizeIGDBGame(results[0])
	igdbCache[cacheKey] = parentGame
	return parentGame, true
}

// findGameByAndroidPackage returns the game file whose ids.android matches pkg,
// treating dots and underscores alike (screenshot filenames lose the difference).
func findGameByAndroidPackage(pkg string) (GameFile, bool) {
	if !looksLikePackageID(pkg) {
		return GameFile{}, false
	}
	games, err := LoadAllGames(GamesDir)
	if err != nil {
		return GameFile{}, false
	}
	want := normalizePackageSeparators(pkg)
	for _, g := range games {
		if g.IDs.Android != "" && normalizePackageSeparators(g.IDs.Android) == want {
			return g, true
		}
	}
	return GameFile{}, false
}

func looksLikePackageID(s string) bool {
	if strings.Contains(s, " ") || !strings.Contains(s, ".") {
		return false
	}
	first := strings.ToLower(strings.SplitN(s, ".", 2)[0])
	return reverseDNSRoots[first]
}

// BuildAndroidPost resolves the game's title (via Google Play when group.Game is
// a package ID), fetches metadata from IGDB, populates the destination image
// filenames on group, and returns the ready-to-write PostData.
func BuildAndroidPost(group *ImageGrouping) (PostData, error) {
	query := group.Game
	if gf, ok := findGameByAndroidPackage(query); ok && gf.IDs.IGDB != "" {
		// Already linked in data/games/*.json (for example by a Takeout or usage
		// import), so reuse that game's IGDB entry instead of searching by title.
		fmt.Printf("  Matched %s to existing game %s (IGDB %s)\n", query, gf.Slug, gf.IDs.IGDB)
		query = "igdb:" + gf.IDs.IGDB
	} else if looksLikePackageID(query) {
		fmt.Printf("  Resolving Google Play title for %s\n", query)
		title, err := ResolvePlayStoreTitle(query)
		if err != nil {
			return PostData{}, err
		}
		fmt.Printf("  Resolved %s -> %s\n", query, title)
		query = title
	}

	fmt.Printf("  Fetching IGDB details for %s\n", query)
	game, err := GetIGDBGame(query)
	if err != nil {
		return PostData{}, err
	}

	imagePaths := make([]string, len(group.Images))
	for i := range group.Images {
		dest := ImageFileName(group.Date, game.Name, i+1)
		group.Images[i].Destination = dest
		imagePaths[i] = "images/posts/" + dest
	}

	return PostData{
		Date:         group.Date,
		Images:       imagePaths,
		Game:         game.Name,
		Genres:       game.Genres,
		Developers:   game.Developers,
		Publishers:   game.Publishers,
		Franchise:    game.Franchise,
		Franchises:   game.Franchises,
		Tags:         game.Tags,
		IgdbId:       strconv.Itoa(game.ID),
		IgdbSlug:     game.Slug,
		Platform:     "Android",
		ReleaseYear:  game.ReleaseYear,
		CoverImageID: game.CoverImageID,
		Paleoplay:    PaleoplayVersion,
	}, nil
}
