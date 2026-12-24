package internal

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	takeoutPlaytimeEntry = "Takeout/Google Play Games Services/Global/Playtime.json"
	takeoutGamesPrefix   = "Takeout/Google Play Games Services/Games/"
)

// TakeoutPlaytimeFragment is one daily playtime record for an Android package.
type TakeoutPlaytimeFragment struct {
	Date        string
	PackageName string
	Seconds     int64
}

// TakeoutUnlockedAchievement is one unlocked achievement from Google Play Games.
type TakeoutUnlockedAchievement struct {
	Name       string `json:"name"`
	UnlockTime int64  `json:"unlockTime"`
}

// TakeoutData holds the parsed contents of a Google Play Games Takeout archive.
type TakeoutData struct {
	Playtime     []TakeoutPlaytimeFragment
	Achievements map[string][]TakeoutUnlockedAchievement // raw folder game name -> unlocked
}

// AndroidPlaytimeGame is the per-game summary stored in data/android-playtime.json.
type AndroidPlaytimeGame struct {
	Name        string `json:"name"`
	PackageName string `json:"packageName"`
	IgdbId      string `json:"igdbId,omitempty"`
	Minutes     int    `json:"minutes"`
	Days        int    `json:"days"`
	FirstPlayed string `json:"firstPlayed"`
	LastPlayed  string `json:"lastPlayed"`
}

// AndroidPlaytimeStore is the JSON schema written to data/android-playtime.json.
type AndroidPlaytimeStore struct {
	ByGame map[string]AndroidPlaytimeGame `json:"byGame"`
	Daily  map[string]map[string]int      `json:"daily"`
}

// AndroidGameAchievements is the per-game achievement record written to
// data/android-achievements.json.
type AndroidGameAchievements struct {
	Name          string                       `json:"name"`
	UnlockedCount int                          `json:"unlockedCount"`
	Unlocked      []TakeoutUnlockedAchievement `json:"unlocked"`
}

type rawTakeoutPlaytime struct {
	DailyPlaytimes []struct {
		UserDate struct {
			Year  int `json:"year"`
			Month int `json:"month"`
			Day   int `json:"day"`
		} `json:"user_date"`
		Fragments []struct {
			PackageName  string `json:"package_name"`
			PlayDuration struct {
				Seconds int64 `json:"seconds"`
			} `json:"play_duration"`
		} `json:"fragments"`
	} `json:"daily_playtimes"`
}

type rawTakeoutAchievements struct {
	Achievements []struct {
		Name                       string `json:"name"`
		State                      string `json:"state"`
		LastUpdatedTimestampMillis int64  `json:"last_updated_timestamp_millis"`
	} `json:"achievements"`
}

// FindLatestTakeoutZip scans dir for zip archives and returns the newest one
// (by filename descending) that contains Google Play Games Playtime.json.
func FindLatestTakeoutZip(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("could not read takeout dir %s: %w", dir, err)
	}
	var zips []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			continue
		}
		zips = append(zips, e.Name())
	}
	sort.Sort(sort.Reverse(sort.StringSlice(zips)))

	for _, name := range zips {
		full := filepath.Join(dir, name)
		if zipContains(full, takeoutPlaytimeEntry) {
			return full, nil
		}
	}
	return "", fmt.Errorf("no Google Play Games Takeout zip containing %s found in %s", takeoutPlaytimeEntry, dir)
}

func zipContains(zipPath, target string) bool {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return false
	}
	defer r.Close()
	for _, f := range r.File {
		if f.Name == target {
			return true
		}
	}
	return false
}

// ParseTakeoutZip reads daily playtime fragments and unlocked achievements from
// a Google Play Games Services Takeout zip archive.
func ParseTakeoutZip(zipPath string) (TakeoutData, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return TakeoutData{}, fmt.Errorf("could not open takeout zip %s: %w", zipPath, err)
	}
	defer r.Close()

	out := TakeoutData{
		Achievements: make(map[string][]TakeoutUnlockedAchievement),
	}

	for _, f := range r.File {
		switch {
		case f.Name == takeoutPlaytimeEntry:
			raw, err := readZipEntry(f)
			if err != nil {
				return TakeoutData{}, err
			}
			var parsed rawTakeoutPlaytime
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return TakeoutData{}, fmt.Errorf("could not parse %s: %w", f.Name, err)
			}
			for _, day := range parsed.DailyPlaytimes {
				if day.UserDate.Year == 0 {
					continue
				}
				dateStr := fmt.Sprintf("%04d-%02d-%02d", day.UserDate.Year, day.UserDate.Month, day.UserDate.Day)
				for _, frag := range day.Fragments {
					if frag.PackageName == "" || frag.PlayDuration.Seconds <= 0 {
						continue
					}
					out.Playtime = append(out.Playtime, TakeoutPlaytimeFragment{
						Date:        dateStr,
						PackageName: frag.PackageName,
						Seconds:     frag.PlayDuration.Seconds,
					})
				}
			}

		case strings.HasPrefix(f.Name, takeoutGamesPrefix) && strings.HasSuffix(f.Name, "/Achievements.json"):
			rel := strings.TrimPrefix(f.Name, takeoutGamesPrefix)
			gameFolder := strings.TrimSuffix(rel, "/Achievements.json")
			if gameFolder == "" || strings.Contains(gameFolder, "/") {
				continue
			}
			raw, err := readZipEntry(f)
			if err != nil {
				continue
			}
			var parsed rawTakeoutAchievements
			if err := json.Unmarshal(raw, &parsed); err != nil {
				continue
			}
			var unlocked []TakeoutUnlockedAchievement
			for _, a := range parsed.Achievements {
				if !strings.EqualFold(a.State, "UNLOCKED") {
					continue
				}
				ts := a.LastUpdatedTimestampMillis / 1000
				unlocked = append(unlocked, TakeoutUnlockedAchievement{
					Name:       strings.TrimSpace(a.Name),
					UnlockTime: ts,
				})
			}
			if len(unlocked) > 0 {
				sort.Slice(unlocked, func(i, j int) bool {
					if unlocked[i].UnlockTime != unlocked[j].UnlockTime {
						return unlocked[i].UnlockTime < unlocked[j].UnlockTime
					}
					return unlocked[i].Name < unlocked[j].Name
				})
				out.Achievements[gameFolder] = unlocked
			}
		}
	}

	return out, nil
}

func readZipEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// ExistingGameSlugs scans data/games/ (and legacy postsDir if present) and
// returns the set of game slugs already in the gamelog.
func ExistingGameSlugs(postsDir string) (map[string]bool, error) {
	existing := make(map[string]bool)
	if games, err := LoadAllGames(GamesDir); err == nil {
		for _, g := range games {
			if g.Slug != "" {
				existing[g.Slug] = true
			}
		}
	}
	entries, err := os.ReadDir(postsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return existing, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		// Match by game slug extracted from filename YYYY-MM-DD-<slug>.md
		name := strings.TrimSuffix(entry.Name(), ".md")
		if len(name) > 11 && name[4] == '-' && name[7] == '-' && name[10] == '-' {
			existing[name[11:]] = true
		}
	}
	return existing, nil
}

// ResolveTakeoutPackage resolves an Android package name to a display title
// (and optional IGDB game) using overrides, Google Play Store, and IGDB.
func ResolveTakeoutPackage(pkg string, overrides map[string]string) (name string, igdbGame *IGDBGame, ignored bool) {
	query := pkg
	if overrides != nil {
		if v, ok := overrides[pkg]; ok {
			if strings.EqualFold(v, "ignore") {
				return "", nil, true
			}
			query = v
		} else if underscore := strings.ReplaceAll(pkg, ".", "_"); overrides[underscore] != "" {
			v := overrides[underscore]
			if strings.EqualFold(v, "ignore") {
				return "", nil, true
			}
			query = v
		}
	}

	if looksLikePackageID(query) {
		if title, err := ResolvePlayStoreTitle(query); err == nil && title != "" {
			query = title
		}
	}

	if IGDBConfigured() {
		if g, err := GetIGDBGame(query); err == nil {
			return g.Name, &g, false
		}
	}

	return query, nil, false
}

// BuildAndroidTakeoutOutputs aggregates parsed Takeout data into the normalized
// playtime and achievement stores (and optionally writes backfill posts for
// Android games meeting minHours that are not yet in content/posts/).
func BuildAndroidTakeoutOutputs(
	data TakeoutData,
	overrides map[string]string,
	playtimePath string,
	achievementsPath string,
	backfill bool,
	minHours float64,
) (playtimeGames int, achGames int, backfilled int, err error) {
	// Aggregate seconds per package and per day.
	type pkgAgg struct {
		totalSec int64
		byDaySec map[string]int64
	}
	byPkg := make(map[string]*pkgAgg)
	for _, f := range data.Playtime {
		agg, ok := byPkg[f.PackageName]
		if !ok {
			agg = &pkgAgg{byDaySec: make(map[string]int64)}
			byPkg[f.PackageName] = agg
		}
		agg.totalSec += f.Seconds
		agg.byDaySec[f.Date] += f.Seconds
	}

	// Sort packages deterministically.
	pkgs := make([]string, 0, len(byPkg))
	for p := range byPkg {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	ptStore, err := LoadAndroidPlaytimeStore(playtimePath)
	if err != nil {
		return 0, 0, 0, err
	}

	byAndroid := make(map[string]GameFile)
	byIGDB := make(map[string]GameFile)
	if existingGames, rErr := LoadAllGames(GamesDir); rErr == nil {
		for _, gf := range existingGames {
			if gf.IDs.Android != "" {
				byAndroid[gf.IDs.Android] = gf
			}
			if gf.IDs.IGDB != "" {
				byIGDB[gf.IDs.IGDB] = gf
			}
		}
	}

	var existingSlugs map[string]bool
	if backfill {
		existingSlugs, _ = ExistingGameSlugs("content/posts")
	}
	minMinutes := int(math.Round(minHours * 60))

	for _, pkg := range pkgs {
		agg := byPkg[pkg]
		totalMin := int(math.Round(float64(agg.totalSec) / 60.0))
		if totalMin <= 0 {
			continue
		}

		if ov, ok := lookupAndroidOverride(overrides, pkg); ok && strings.EqualFold(ov, "ignore") {
			continue
		}

		var name, slug, igdbID string
		var igdbGame *IGDBGame

		// Fast path: already linked in data/games/*.json by ids.android.
		if gf, ok := byAndroid[pkg]; ok {
			if gf.Hidden {
				continue
			}
			slug = gf.Slug
			name = gf.Name
			igdbID = gf.IDs.IGDB
		} else {
			var ignored bool
			name, igdbGame, ignored = ResolveTakeoutPackage(pkg, overrides)
			if ignored || name == "" {
				continue
			}
			if igdbGame != nil && igdbGame.ID > 0 {
				igdbID = strconv.Itoa(igdbGame.ID)
				if gf, ok := byIGDB[igdbID]; ok {
					if gf.Hidden {
						continue
					}
					slug = gf.Slug
					name = gf.Name
				}
			}
			if slug == "" {
				slug = GameSlug(name)
			}
			if slug == "" {
				slug = GameSlug(pkg)
			}
		}

		dates := make([]string, 0, len(agg.byDaySec))
		for d, sec := range agg.byDaySec {
			dates = append(dates, d)
			mins := int(math.Round(float64(sec) / 60.0))
			if mins <= 0 {
				continue
			}
			if ptStore.Daily[d] == nil {
				ptStore.Daily[d] = make(map[string]int)
			}
			if mins > ptStore.Daily[d][slug] {
				ptStore.Daily[d][slug] = mins
			}
		}
		sort.Strings(dates)

		entry := ptStore.ByGame[slug]
		entry.Name = name
		entry.PackageName = pkg
		if igdbID != "" {
			entry.IgdbId = igdbID
		}
		ptStore.ByGame[slug] = entry

		if backfill && totalMin >= minMinutes && !existingSlugs[slug] && igdbGame != nil {
			postData := PostData{
				Date:         entry.LastPlayed,
				Game:         igdbGame.Name,
				Genres:       igdbGame.Genres,
				Developers:   igdbGame.Developers,
				Publishers:   igdbGame.Publishers,
				Franchise:    igdbGame.Franchise,
				Franchises:   igdbGame.Franchises,
				Tags:         igdbGame.Tags,
				IgdbId:       igdbID,
				IgdbSlug:     igdbGame.Slug,
				Platform:     "Android",
				ReleaseYear:  igdbGame.ReleaseYear,
				Backfill:     true,
				Paleoplay:    PaleoplayVersion,
				CoverImageID: igdbGame.CoverImageID,
			}
			if cover, cErr := EnsureCover(postData.Game, "", igdbGame.CoverImageID); cErr == nil {
				postData.Cover = cover
			}
			if wErr := WritePost(postData); wErr == nil {
				existingSlugs[slug] = true
				backfilled++
			}
		}
	}

	RecomputeAndroidPlaytimeTotals(&ptStore)

	if err := writeJSONFile(playtimePath, ptStore); err != nil {
		return 0, 0, backfilled, err
	}

	achStore := make(map[string]AndroidGameAchievements)
	for rawName, unlocked := range data.Achievements {
		cleanName := strings.ReplaceAll(rawName, "_", ":")
		slug := GameSlug(cleanName)
		if slug == "" {
			continue
		}
		achStore[slug] = AndroidGameAchievements{
			Name:          cleanName,
			UnlockedCount: len(unlocked),
			Unlocked:      unlocked,
		}
	}
	if err := writeJSONFile(achievementsPath, achStore); err != nil {
		return len(ptStore.ByGame), 0, backfilled, err
	}

	_, _ = MergeAndroidTakeoutIntoGames(GamesDir, ptStore, achStore)
	return len(ptStore.ByGame), len(achStore), backfilled, nil
}

// MergeAndroidTakeoutIntoGames upserts Google Play Games playtime and achievements
// into data/games/<slug>.json so every Android game from Takeout has a game record.
// Existing games are matched by slug, Android package ID, or IGDB ID (including
// via IGDB lookup for new titles) so alternate Play Games display names such as
// "Pokémon TCG Pocket" merge into "Pokémon Trading Card Game Pocket" instead of
// creating duplicates. Hidden games are skipped.
func MergeAndroidTakeoutIntoGames(dir string, ptStore AndroidPlaytimeStore, achStore map[string]AndroidGameAchievements) (int, error) {
	existing, err := LoadAllGames(dir)
	if err != nil {
		return 0, err
	}
	bySlug := make(map[string]GameFile, len(existing))
	byAndroid := make(map[string]string, len(existing))
	byIGDB := make(map[string]string, len(existing))
	for _, g := range existing {
		if g.Slug == "" {
			continue
		}
		bySlug[g.Slug] = g
		if g.IDs.Android != "" {
			byAndroid[g.IDs.Android] = g.Slug
		}
		if g.IDs.IGDB != "" {
			byIGDB[g.IDs.IGDB] = g.Slug
		}
	}

	slugSet := make(map[string]bool, len(ptStore.ByGame)+len(achStore))
	for s := range ptStore.ByGame {
		slugSet[s] = true
	}
	for s := range achStore {
		slugSet[s] = true
	}
	slugs := make([]string, 0, len(slugSet))
	for s := range slugSet {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)

	updated := 0
	for _, slug := range slugs {
		pt, hasPT := ptStore.ByGame[slug]
		ach, hasAch := achStore[slug]

		name := pt.Name
		if name == "" {
			name = ach.Name
		}
		cleanName := strings.ReplaceAll(name, ":s ", "'s ")

		// Resolve against existing library by slug, Android package ID, or IGDB ID.
		targetSlug := ""
		if _, ok := bySlug[slug]; ok {
			targetSlug = slug
		} else if hasPT && pt.PackageName != "" {
			if s, ok := byAndroid[pt.PackageName]; ok {
				targetSlug = s
			}
		}
		if targetSlug == "" && hasPT && pt.IgdbId != "" {
			if s, ok := byIGDB[pt.IgdbId]; ok {
				targetSlug = s
			}
		}

		var lookedUpIGDB *IGDBGame
		if targetSlug == "" && IGDBConfigured() && cleanName != "" {
			if ig, igErr := GetIGDBGame(cleanName); igErr == nil {
				lookedUpIGDB = &ig
				if ig.ID > 0 {
					if s, ok := byIGDB[strconv.Itoa(ig.ID)]; ok {
						targetSlug = s
					}
				}
			}
		}

		var g GameFile
		isNew := false
		if targetSlug != "" {
			g = bySlug[targetSlug]
			if g.Hidden {
				continue
			}
			if !slices.Contains(g.Platforms, "Android") {
				g.Platforms = append(g.Platforms, "Android")
			}
		} else {
			isNew = true
			g = GameFile{
				Slug:      slug,
				Name:      cleanName,
				Platforms: []string{"Android"},
				Paleoplay: PaleoplayVersion,
			}
		}

		if hasPT {
			if pt.IgdbId != "" && g.IDs.IGDB == "" {
				g.IDs.IGDB = pt.IgdbId
			}
			if pt.PackageName != "" && g.IDs.Android == "" {
				g.IDs.Android = pt.PackageName
			}
			if pt.FirstPlayed != "" && (g.FirstPlayed == "" || pt.FirstPlayed < g.FirstPlayed) {
				g.FirstPlayed = pt.FirstPlayed
			}
			if pt.LastPlayed != "" && (g.LastPlayed == "" || pt.LastPlayed > g.LastPlayed) {
				g.LastPlayed = pt.LastPlayed
			}
			if pt.Minutes > 0 {
				if g.Playtime == nil {
					g.Playtime = &GamePlaytime{ByPlatform: map[string]int{}}
				}
				if g.Playtime.ByPlatform == nil {
					g.Playtime.ByPlatform = map[string]int{}
				}
				if pt.Minutes > g.Playtime.ByPlatform["Android"] {
					g.Playtime.ByPlatform["Android"] = pt.Minutes
				}
				total := 0
				for _, m := range g.Playtime.ByPlatform {
					total += m
				}
				g.Playtime.Minutes = total
			}
		}

		if hasAch && len(ach.Unlocked) > 0 {
			for _, u := range ach.Unlocked {
				if u.UnlockTime <= 0 {
					continue
				}
				d := time.Unix(u.UnlockTime, 0).UTC().Format("2006-01-02")
				if g.FirstPlayed == "" || d < g.FirstPlayed {
					g.FirstPlayed = d
				}
				if g.LastPlayed == "" || d > g.LastPlayed {
					g.LastPlayed = d
				}
			}
			if g.Achievements == nil || len(g.Achievements.Unlocked) == 0 {
				unlocked := make([]UnlockedAchievement, 0, len(ach.Unlocked))
				for _, u := range ach.Unlocked {
					unlocked = append(unlocked, UnlockedAchievement{
						Name:       u.Name,
						UnlockTime: u.UnlockTime,
					})
				}
				g.Achievements = &GameAchievementsRecord{
					Total:         len(unlocked),
					UnlockedCount: len(unlocked),
					Unlocked:      unlocked,
				}
			}
		}

		if isNew && g.IDs.IGDB == "" && lookedUpIGDB != nil {
			ig := *lookedUpIGDB
			if ig.ID > 0 {
				g.IDs.IGDB = strconv.Itoa(ig.ID)
			}
			if ig.Slug != "" {
				g.IDs.IGDBSlug = ig.Slug
			}
			if len(ig.Genres) > 0 {
				g.Genres = ig.Genres
			}
			if len(ig.Developers) > 0 {
				g.Developers = normalizeCompanyList(ig.Developers)
			}
			if len(ig.Publishers) > 0 {
				g.Publishers = normalizeCompanyList(ig.Publishers)
			}
			if len(ig.Franchises) > 0 {
				g.Franchises = ig.Franchises
			} else if ig.Franchise != "" {
				g.Franchises = []string{ig.Franchise}
			}
			if len(ig.Tags) > 0 {
				g.Tags = ig.Tags
			}
			if ig.ReleaseYear > 0 {
				g.ReleaseYear = ig.ReleaseYear
			}
			if cover, cErr := EnsureCover(g.Name, "", ig.CoverImageID); cErr == nil {
				g.Cover = cover
			}
		}

		if err := WriteGameFileTo(dir, g); err == nil {
			bySlug[g.Slug] = g
			if g.IDs.Android != "" {
				byAndroid[g.IDs.Android] = g.Slug
			}
			if g.IDs.IGDB != "" {
				byIGDB[g.IDs.IGDB] = g.Slug
			}
			updated++
		}
	}
	return updated, nil
}
