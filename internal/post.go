package internal

import (
	"errors"
	"unicode"

	"fmt"
	"golang.org/x/text/unicode/norm"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// PaleoplayVersion is stamped on each game file by augment. Bump it whenever
// the metadata augment writes changes (new fields, new IGDB mapping rules) so
// that "paleoplay augment" refreshes existing games without --force.
// 7: IGDB collections merged into franchises, crossover franchise cap.
var PaleoplayVersion = 7

type PostData struct {
	Date         string   `yaml:"dates"`
	Images       []string `yaml:"images"`
	Game         string   `yaml:"games"`
	Genres       []string `yaml:"genres"`
	Developers   []string `yaml:"developers"`
	Publishers   []string `yaml:"publishers"`
	Franchise    string   `yaml:"franchises"`
	Franchises   []string `yaml:"-"`
	Tags         []string `yaml:"tags"`
	SteamId      string   `yaml:"steamId"`
	IgdbId       string   `yaml:"igdbId"`
	IgdbSlug     string   `yaml:"igdbSlug,omitempty"`
	Platform     string   `yaml:"platform"`
	Cover        string   `yaml:"cover"`
	ReleaseYear  int      `yaml:"releaseYear"`
	Backfill     bool     `yaml:"backfill"`
	Paleoplay    int      `yaml:"paleoplay"`
	CoverImageID string   `yaml:"-"`
}

var (
	nonSlugRe         = regexp.MustCompile(`[^a-z0-9]+`)
	multiSpaceRe      = regexp.MustCompile(`\s+`)
	trademarkReplacer = strings.NewReplacer("™", "", "®", "", "©", "")
	// Apostrophe look-alikes: ASCII, curly quotes, modifier letter, grave, acute, prime.
	apostropheReplacer = strings.NewReplacer("'", "", "’", "", "‘", "", "ʼ", "", "`", "", "´", "", "′", "")
	// Lowercase letters with no Unicode decomposition to a base letter.
	letterFoldReplacer = strings.NewReplacer(
		"ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "ł", "l",
		"đ", "d", "ð", "d", "þ", "th", "ı", "i", "ħ", "h",
	)
)

// CleanGameName strips trademark/copyright symbols (™, ®, ©) and collapses extra spaces.
func CleanGameName(game string) string {
	s := trademarkReplacer.Replace(game)
	return strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
}

// GameSlug returns a clean [a-z0-9-] slug for a game title. It is the single
// source of truth for game file names, cover names, image names and URLs, and
// must stay in step with slugify in the gamelog frontend (src/lib/gamelog.ts).
//
// Accented letters are folded to ASCII ("Pokémon" -> "pokemon") and apostrophes
// are removed ("Assassin's" -> "assassins"), so neither splits a word with a
// hyphen. Any other run of characters outside [a-z0-9] becomes a single hyphen.
func GameSlug(game string) string {
	s := trademarkReplacer.Replace(game)
	s = apostropheReplacer.Replace(s)
	s = foldToASCII(strings.ToLower(strings.TrimSpace(s)))
	s = nonSlugRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// foldToASCII strips diacritics (é -> e, ñ -> n) by decomposing to NFKD and
// dropping combining marks, after expanding letters that have no decomposition.
// NFKD also maps compatibility forms such as full-width letters to ASCII.
func foldToASCII(s string) string {
	s = letterFoldReplacer.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range norm.NFKD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (p *PostData) FileName() string {
	return fmt.Sprintf("%s-%s.md", p.Date, GameSlug(p.Game))
}

type ImageGrouping struct {
	SteamId string
	// Game holds the resolved game lookup key for non-Steam sources (e.g. Android).
	Game   string
	Date   string
	Images []Image
}

func (g ImageGrouping) Label() string {
	if g.SteamId != "" {
		return g.SteamId
	}
	return g.Game
}

type Image struct {
	Source      string
	Destination string
	// Screenshot is the page the image came from, so a published post can be
	// recorded in state without re-deriving it.
	Screenshot string
}

func firstNonEmptySlice(primary, fallback []string) []string {
	if len(primary) > 0 {
		return primary
	}
	return fallback
}

// BuildPost gathers everything a game record needs for a Steam session. When
// IGDB is configured it queries IGDB first (avoiding unnecessary Steam store
// calls and supporting delisted Steam games), falling back to Steam appdetails
// only when IGDB is unconfigured, misses the game, or omits a field.
func BuildPost(group ImageGrouping) (PostData, error) {
	postData := PostData{
		SteamId:   group.SteamId,
		Date:      group.Date,
		Images:    Map(group.Images, func(i Image) string { return "images/posts/" + i.Destination }),
		Game:      group.Game,
		Platform:  "Steam",
		Paleoplay: PaleoplayVersion,
	}

	if IGDBConfigured() {
		fmt.Printf("  Fetching IGDB details for Steam app %s (%s)\n", group.SteamId, group.Game)
		igdbGame, err := GetIGDBGameBySteamID(group.SteamId, group.Game)
		if err == nil {
			if postData.Game == "" {
				postData.Game = igdbGame.Name
			}
			postData.IgdbId = strconv.Itoa(igdbGame.ID)
			postData.IgdbSlug = igdbGame.Slug
			postData.Genres = igdbGame.Genres
			postData.Developers = igdbGame.Developers
			postData.Publishers = igdbGame.Publishers
			postData.Franchise = igdbGame.Franchise
			postData.Franchises = igdbGame.Franchises
			postData.Tags = igdbGame.Tags
			postData.ReleaseYear = igdbGame.ReleaseYear
			postData.CoverImageID = igdbGame.CoverImageID

			if len(postData.Genres) == 0 || len(postData.Developers) == 0 || len(postData.Publishers) == 0 {
				if apiDetails, apiErr := cachedSteamApiDetails(group.SteamId); apiErr == nil {
					postData.Genres = firstNonEmptySlice(postData.Genres, apiDetails.Genres)
					postData.Developers = firstNonEmptySlice(postData.Developers, apiDetails.Developers)
					postData.Publishers = firstNonEmptySlice(postData.Publishers, apiDetails.Publishers)
				}
			}
			return postData, nil
		}
		fmt.Printf("  IGDB lookup failed for %s (%s), falling back to Steam: %v\n", group.SteamId, group.Game, err)
	}

	fmt.Printf("  Fetching game details for %s\n", group.SteamId)
	apiDetails, err := cachedSteamApiDetails(group.SteamId)
	if err != nil {
		return PostData{}, err
	}
	postData.Game = apiDetails.Name

	fmt.Printf("  Fetching store details for %s\n", group.SteamId)
	storeDetails, err := GetGameStoreDetails(group.SteamId)
	if err != nil {
		return PostData{}, err
	}
	postData.Franchise = storeDetails.Franchise
	postData.Genres = apiDetails.Genres
	postData.Developers = apiDetails.Developers
	postData.Publishers = apiDetails.Publishers
	postData.Tags = storeDetails.Tags
	return postData, nil
}

var gameApiDetails = make(map[string]GameApiDetails)
var gameStoreDetails = make(map[string]GameStoreDetails)

func cachedSteamApiDetails(steamId string) (GameApiDetails, error) {
	if details, ok := gameApiDetails[steamId]; ok {
		return details, nil
	}
	details, err := GetGameApiDetails(steamId)
	if err != nil {
		return GameApiDetails{}, err
	}
	gameApiDetails[steamId] = details
	return details, nil
}

func AugmentPost(postData PostData) {
	if postData.SteamId == "" && postData.IgdbId != "" {
		if !IGDBConfigured() {
			return
		}
		igdbGame, err := GetIGDBGame("igdb:" + postData.IgdbId)
		if err != nil {
			fmt.Println(err)
			return
		}
		postData.Genres = firstNonEmptySlice(igdbGame.Genres, postData.Genres)
		postData.Developers = firstNonEmptySlice(igdbGame.Developers, postData.Developers)
		postData.Publishers = firstNonEmptySlice(igdbGame.Publishers, postData.Publishers)
		postData.Franchise = igdbGame.Franchise
		postData.Tags = igdbGame.Tags
		if igdbGame.ReleaseYear > 0 {
			postData.ReleaseYear = igdbGame.ReleaseYear
		}
		if cover, err := EnsureCover(postData.Game, "", igdbGame.CoverImageID); err == nil {
			postData.Cover = cover
		}
		postData.Paleoplay = PaleoplayVersion
		if err := WritePost(postData); err != nil {
			fmt.Println(err)
		}
		return
	}

	steamId := postData.SteamId
	if IGDBConfigured() {
		igdbGame, err := GetIGDBGameBySteamID(steamId, postData.Game)
		if err == nil {
			postData.IgdbId = strconv.Itoa(igdbGame.ID)
			postData.IgdbSlug = igdbGame.Slug
			postData.Genres = igdbGame.Genres
			postData.Developers = igdbGame.Developers
			postData.Publishers = igdbGame.Publishers
			postData.Franchise = igdbGame.Franchise
			postData.Franchises = igdbGame.Franchises
			postData.Tags = igdbGame.Tags
			if igdbGame.ReleaseYear > 0 {
				postData.ReleaseYear = igdbGame.ReleaseYear
			}
			if len(postData.Genres) == 0 || len(postData.Developers) == 0 || len(postData.Publishers) == 0 {
				if apiDetails, err := cachedSteamApiDetails(steamId); err == nil {
					postData.Genres = firstNonEmptySlice(postData.Genres, apiDetails.Genres)
					postData.Developers = firstNonEmptySlice(postData.Developers, apiDetails.Developers)
					postData.Publishers = firstNonEmptySlice(postData.Publishers, apiDetails.Publishers)
				}
			}
			if postData.Platform == "" {
				postData.Platform = "Steam"
			}
			if cover, err := EnsureCover(postData.Game, steamId, igdbGame.CoverImageID); err == nil {
				postData.Cover = cover
			}
			postData.Paleoplay = PaleoplayVersion
			if err := WritePost(postData); err != nil {
				fmt.Println(err)
			}
			return
		}
		fmt.Printf("  IGDB lookup failed for %s (%s), falling back to Steam: %v\n", steamId, postData.Game, err)
	}

	apiDetails, err := cachedSteamApiDetails(steamId)
	if err != nil {
		fmt.Println(err)
		return
	}
	storeDetails, inCache := gameStoreDetails[steamId]
	if !inCache {
		var err error
		storeDetails, err = GetGameStoreDetails(steamId)
		gameStoreDetails[steamId] = storeDetails
		if err != nil {
			fmt.Println(err)
			return
		}
	}
	postData.Franchise = storeDetails.Franchise
	postData.Genres = apiDetails.Genres
	postData.Developers = apiDetails.Developers
	postData.Publishers = apiDetails.Publishers
	postData.Tags = storeDetails.Tags
	if postData.Platform == "" {
		postData.Platform = "Steam"
	}
	if cover, err := EnsureCover(postData.Game, steamId, ""); err == nil {
		postData.Cover = cover
	}
	postData.Paleoplay = PaleoplayVersion
	if err := WritePost(postData); err != nil {
		fmt.Println(err)
	}
}

// AugmentGame refreshes IGDB/Steam metadata, releaseYear, and local cover art
// on a single data/games/<slug>.json file while preserving sessions, playtime,
// achievements, and manual notes/status/rating.
// coverKey names an existing game's cover after its file slug, so games whose
// slug differs from their display name (older imports such as "c-c3") keep
// their existing cover instead of gaining a duplicate.
func coverKey(g GameFile) string {
	if g.Slug != "" {
		return g.Slug
	}
	return g.Name
}

// ErrIGDBUnavailable means an IGDB request failed for a reason other than "no
// match" (bad credentials, rate limiting, outage). Augment stops on it rather
// than writing degraded metadata for every remaining game.
var ErrIGDBUnavailable = errors.New("IGDB unavailable")

func AugmentGame(g GameFile) error {
	if g.IDs.Steam == "" && g.IDs.IGDB != "" {
		if !IGDBConfigured() {
			return nil
		}
		igdbGame, err := GetIGDBGame("igdb:" + g.IDs.IGDB)
		if err != nil {
			if !errors.Is(err, ErrIGDBNotFound) {
				return fmt.Errorf("%w: %v", ErrIGDBUnavailable, err)
			}
			return err
		}
		if igdbGame.Slug != "" {
			g.IDs.IGDBSlug = igdbGame.Slug
		}
		g.Genres = firstNonEmptySlice(igdbGame.Genres, g.Genres)
		g.Developers = firstNonEmptySlice(igdbGame.Developers, g.Developers)
		g.Publishers = firstNonEmptySlice(igdbGame.Publishers, g.Publishers)
		if len(igdbGame.Franchises) > 0 {
			g.Franchises = igdbGame.Franchises
		} else if igdbGame.Franchise != "" {
			g.Franchises = []string{igdbGame.Franchise}
		}
		g.Tags = igdbGame.Tags
		if igdbGame.ReleaseYear > 0 {
			g.ReleaseYear = igdbGame.ReleaseYear
		}
		if cover, err := EnsureCover(coverKey(g), "", igdbGame.CoverImageID); err == nil {
			g.Cover = cover
		}
		g.Paleoplay = PaleoplayVersion
		return WriteGameFile(g)
	}

	if g.IDs.Steam != "" {
		steamId := g.IDs.Steam
		if IGDBConfigured() {
			// Keep an IGDB link that's already recorded (it may have been
			// corrected by hand) rather than re-resolving it from the Steam ID.
			var igdbGame IGDBGame
			var err error
			if g.IDs.IGDB != "" {
				igdbGame, err = GetIGDBGame("igdb:" + g.IDs.IGDB)
			} else {
				igdbGame, err = GetIGDBGameBySteamID(steamId, g.Name)
			}
			if err == nil {
				g.IDs.IGDB = strconv.Itoa(igdbGame.ID)
				if igdbGame.Slug != "" {
					g.IDs.IGDBSlug = igdbGame.Slug
				}
				g.Genres = igdbGame.Genres
				g.Developers = igdbGame.Developers
				g.Publishers = igdbGame.Publishers
				if len(igdbGame.Franchises) > 0 {
					g.Franchises = igdbGame.Franchises
				} else if igdbGame.Franchise != "" {
					g.Franchises = []string{igdbGame.Franchise}
				}
				g.Tags = igdbGame.Tags
				if igdbGame.ReleaseYear > 0 {
					g.ReleaseYear = igdbGame.ReleaseYear
				}
				if len(g.Genres) == 0 || len(g.Developers) == 0 || len(g.Publishers) == 0 {
					if apiDetails, err := cachedSteamApiDetails(steamId); err == nil {
						g.Genres = firstNonEmptySlice(g.Genres, apiDetails.Genres)
						g.Developers = firstNonEmptySlice(g.Developers, apiDetails.Developers)
						g.Publishers = firstNonEmptySlice(g.Publishers, apiDetails.Publishers)
					}
				}
				if cover, err := EnsureCover(coverKey(g), steamId, igdbGame.CoverImageID); err == nil {
					g.Cover = cover
				}
				g.Paleoplay = PaleoplayVersion
				return WriteGameFile(g)
			}
			// Only fall back to Steam store metadata when IGDB genuinely has
			// no match. Any other error (bad credentials, rate limit, outage)
			// would otherwise overwrite good IGDB metadata with Steam's.
			if !errors.Is(err, ErrIGDBNotFound) {
				return fmt.Errorf("%w: %v", ErrIGDBUnavailable, err)
			}
			fmt.Printf("  No IGDB match for %s (%s), falling back to Steam: %v\n", steamId, g.Name, err)
		}

		apiDetails, err := cachedSteamApiDetails(steamId)
		if err != nil {
			return err
		}
		storeDetails, inCache := gameStoreDetails[steamId]
		if !inCache {
			storeDetails, err = GetGameStoreDetails(steamId)
			gameStoreDetails[steamId] = storeDetails
			if err != nil {
				return err
			}
		}
		if storeDetails.Franchise != "" {
			g.Franchises = []string{storeDetails.Franchise}
		}
		g.Genres = apiDetails.Genres
		g.Developers = apiDetails.Developers
		g.Publishers = apiDetails.Publishers
		g.Tags = storeDetails.Tags
		if cover, err := EnsureCover(coverKey(g), steamId, ""); err == nil {
			g.Cover = cover
		}
		g.Paleoplay = PaleoplayVersion
		return WriteGameFile(g)
	}
	return nil
}

// WritePost upserts the post's session and metadata into data/games/<slug>.json.
func WritePost(postData PostData) error {
	return UpsertPostToGameFile(postData)
}

func GroupScreenshots(screenshots []Screenshot) (imageGroupings []ImageGrouping) {
	gameOnDate := GroupByProperty(screenshots, func(s Screenshot) string { return s.Date.Format("2006-01-02") + s.Game })
	for _, v := range gameOnDate {
		images := make([]Image, len(v))
		for i := range v {
			images[i] = Image{Source: v[i].ImageURL, Destination: v[i].FileName(i + 1), Screenshot: v[i].URL}
		}
		imageGrouping := ImageGrouping{
			SteamId: v[0].SteamId,
			Game:    v[0].Game,
			Date:    v[0].Date.Format("2006-01-02"),
			Images:  images,
		}
		imageGroupings = append(imageGroupings, imageGrouping)
	}
	// Map iteration order is random, so sort to keep runs reproducible and to
	// make the cap below take the oldest posts first.
	sort.Slice(imageGroupings, func(i, j int) bool {
		if imageGroupings[i].Date != imageGroupings[j].Date {
			return imageGroupings[i].Date < imageGroupings[j].Date
		}
		return imageGroupings[i].SteamId < imageGroupings[j].SteamId
	})
	return
}

// DeferRecentGroups holds back posts dated today. More screenshots can still be
// uploaded before the day is out, and they would arrive after the post was
// written: writePost truncates by filename and image names restart at 1, so the
// later run would replace the post and clobber its images rather than add to
// them. Once a day has passed no new screenshot can carry that date, so
// deferring only the current day is enough.
func DeferRecentGroups(groups []ImageGrouping, now time.Time) []ImageGrouping {
	today := now.UTC().Format("2006-01-02")
	kept := make([]ImageGrouping, 0, len(groups))
	for _, group := range groups {
		if group.Date >= today {
			fmt.Printf("Deferring post for %s on %s until the day is complete\n", group.Label(), group.Date)
			continue
		}
		kept = append(kept, group)
	}
	return kept
}

// CapGroups trims whole posts off the end until the run would compress no more
// than max images, guarding against a state mismatch turning into a thousand
// Tinify calls. Groups are never split: a partially published post would be
// rewritten with only its remaining images next run, because the filename is
// derived from the date and game rather than the images.
func CapGroups(groups []ImageGrouping, max int) []ImageGrouping {
	if max <= 0 {
		return groups
	}
	images := 0
	for i, group := range groups {
		// Always allow the first post through, even if it alone exceeds the
		// cap, or an oversized post would stall every future run.
		if i > 0 && images+len(group.Images) > max {
			fmt.Printf("Capping run at %d posts (%d images); %d posts left for next run\n",
				i, images, len(groups)-i)
			return groups[:i]
		}
		images += len(group.Images)
	}
	return groups
}
