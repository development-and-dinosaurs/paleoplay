package internal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DailyUsageExport matches the JSON schema written by paleoplay-android
// (usage-YYYY-MM-DD.json).
type DailyUsageExport struct {
	SchemaVersion int              `json:"schemaVersion"`
	Date          string           `json:"date"`
	DeviceID      string           `json:"deviceId,omitempty"`
	Timezone      string           `json:"timezone"`
	ExportedAt    string           `json:"exportedAt"`
	Games         []GameUsageEntry `json:"games"`
}

// GameUsageEntry is one game's foreground playtime for a single calendar day.
type GameUsageEntry struct {
	PackageName  string `json:"packageName"`
	AppName      string `json:"appName"`
	Minutes      int    `json:"minutes"`
	ForegroundMs int64  `json:"foregroundMs"`
}

// LoadAndroidPlaytimeStore loads data/android-playtime.json if it exists, or
// returns an initialized empty store.
func LoadAndroidPlaytimeStore(path string) (AndroidPlaytimeStore, error) {
	store := AndroidPlaytimeStore{
		ByGame: make(map[string]AndroidPlaytimeGame),
		Daily:  make(map[string]map[string]int),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return store, err
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return store, err
	}
	if store.ByGame == nil {
		store.ByGame = make(map[string]AndroidPlaytimeGame)
	}
	if store.Daily == nil {
		store.Daily = make(map[string]map[string]int)
	}
	return store, nil
}

// RecomputeAndroidPlaytimeTotals rebuilds ByGame minutes, days, firstPlayed,
// and lastPlayed strictly from Daily so Takeout and daily usage exports stay
// consistent without double-counting.
func RecomputeAndroidPlaytimeTotals(store *AndroidPlaytimeStore) {
	type agg struct {
		minutes int
		days    int
		first   string
		last    string
	}
	totals := make(map[string]*agg)

	dates := make([]string, 0, len(store.Daily))
	for d := range store.Daily {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	for _, d := range dates {
		for slug, mins := range store.Daily[d] {
			if mins <= 0 {
				continue
			}
			a, ok := totals[slug]
			if !ok {
				a = &agg{first: d, last: d}
				totals[slug] = a
			}
			a.minutes += mins
			a.days++
			if d < a.first {
				a.first = d
			}
			if d > a.last {
				a.last = d
			}
		}
	}

	for slug, a := range totals {
		entry := store.ByGame[slug]
		if entry.Name == "" {
			entry.Name = slug
		}
		entry.Minutes = a.minutes
		entry.Days = a.days
		entry.FirstPlayed = a.first
		entry.LastPlayed = a.last
		store.ByGame[slug] = entry
	}
}

// LoadAndroidUsageDir reads all usage-*.json files from dir sorted by filename.
func LoadAndroidUsageDir(dir string) ([]DailyUsageExport, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("could not read android usage dir %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		lower := strings.ToLower(e.Name())
		if strings.HasPrefix(lower, "usage-") && strings.HasSuffix(lower, ".json") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)

	exports := make([]DailyUsageExport, 0, len(files))
	for _, name := range files {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		var exp DailyUsageExport
		if err := json.Unmarshal(raw, &exp); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		if len(exp.Date) != 10 {
			continue
		}
		exports = append(exports, exp)
	}
	return exports, nil
}

// MergeAndroidUsageDir ingests daily usage-*.json files exported by
// paleoplay-android, merges them idempotently into data/android-playtime.json
// (taking max(existing, incoming) per date+slug), and upserts into data/games/.
func MergeAndroidUsageDir(
	dir string,
	overrides map[string]string,
	playtimePath string,
	gamesDir string,
) (daysProcessed int, gamesTouched int, err error) {
	exports, err := LoadAndroidUsageDir(dir)
	if err != nil {
		return 0, 0, err
	}
	if len(exports) == 0 {
		return 0, 0, nil
	}

	ptStore, err := LoadAndroidPlaytimeStore(playtimePath)
	if err != nil {
		return 0, 0, err
	}

	// Index existing data/games/*.json so known Android packages and IGDB IDs
	// map straight to their canonical slug (and respect hidden: true).
	byAndroid := make(map[string]GameFile)
	byIGDB := make(map[string]GameFile)
	if gamesDir != "" {
		if existing, rErr := LoadAllGames(gamesDir); rErr == nil {
			for _, gf := range existing {
				if gf.IDs.Android != "" {
					byAndroid[gf.IDs.Android] = gf
				}
				if gf.IDs.IGDB != "" {
					byIGDB[gf.IDs.IGDB] = gf
				}
			}
		}
	}

	type resolvedPkg struct {
		slug    string
		name    string
		igdbID  string
		ignored bool
	}
	pkgCache := make(map[string]resolvedPkg)

	resolvePkg := func(entry GameUsageEntry) resolvedPkg {
		if cached, ok := pkgCache[entry.PackageName]; ok {
			return cached
		}

		// Check overrides first (supports dotted or underscored package name).
		if ov, ok := lookupAndroidOverride(overrides, entry.PackageName); ok {
			if strings.EqualFold(ov, "ignore") {
				res := resolvedPkg{ignored: true}
				pkgCache[entry.PackageName] = res
				return res
			}
		}

		// Fast path: already linked in data/games/*.json by ids.android.
		if gf, ok := byAndroid[entry.PackageName]; ok {
			if gf.Hidden {
				res := resolvedPkg{ignored: true}
				pkgCache[entry.PackageName] = res
				return res
			}
			res := resolvedPkg{slug: gf.Slug, name: gf.Name, igdbID: gf.IDs.IGDB}
			pkgCache[entry.PackageName] = res
			return res
		}

		name, igdbGame, ignored := ResolveTakeoutPackage(entry.PackageName, overrides)
		if ignored {
			res := resolvedPkg{ignored: true}
			pkgCache[entry.PackageName] = res
			return res
		}
		// Fall back to the Android app's PackageManager label for sideloaded /
		// delisted games that aren't on Google Play.
		if (name == "" || name == entry.PackageName) && entry.AppName != "" {
			name = entry.AppName
			if igdbGame == nil && IGDBConfigured() {
				if g, gErr := GetIGDBGame(name); gErr == nil {
					igdbGame = &g
					if g.Name != "" {
						name = g.Name
					}
				}
			}
		}
		if name == "" {
			name = entry.PackageName
		}

		igdbID := ""
		if igdbGame != nil && igdbGame.ID > 0 {
			igdbID = strconv.Itoa(igdbGame.ID)
			if gf, ok := byIGDB[igdbID]; ok {
				if gf.Hidden {
					res := resolvedPkg{ignored: true}
					pkgCache[entry.PackageName] = res
					return res
				}
				res := resolvedPkg{slug: gf.Slug, name: gf.Name, igdbID: igdbID}
				pkgCache[entry.PackageName] = res
				return res
			}
		}

		slug := GameSlug(name)
		if slug == "" {
			slug = GameSlug(entry.PackageName)
		}
		res := resolvedPkg{slug: slug, name: name, igdbID: igdbID}
		pkgCache[entry.PackageName] = res
		return res
	}

	// Group exports by date so we can sum across distinct devices for the same
	// (date, game) while remaining idempotent. If a date has any device-tagged
	// exports, ignore legacy un-tagged exports for that date to prevent double
	// counting during migration from v0.4.1 -> v0.4.2.
	byDate := make(map[string][]DailyUsageExport)
	for _, exp := range exports {
		byDate[exp.Date] = append(byDate[exp.Date], exp)
	}
	dates := make([]string, 0, len(byDate))
	for d := range byDate {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	touched := make(map[string]bool)
	for _, date := range dates {
		dayExports := byDate[date]
		hasDeviceTagged := false
		for _, exp := range dayExports {
			if exp.DeviceID != "" {
				hasDeviceTagged = true
				break
			}
		}

		// Keep latest export per deviceId for this date.
		latestByDevice := make(map[string]DailyUsageExport)
		for _, exp := range dayExports {
			if hasDeviceTagged && exp.DeviceID == "" {
				continue
			}
			key := exp.DeviceID
			if prev, ok := latestByDevice[key]; !ok || exp.ExportedAt >= prev.ExportedAt {
				latestByDevice[key] = exp
			}
		}

		daySumBySlug := make(map[string]int)
		for _, exp := range latestByDevice {
			daysProcessed++
			for _, g := range exp.Games {
				if g.Minutes <= 0 || g.PackageName == "" {
					continue
				}
				res := resolvePkg(g)
				if res.ignored || res.slug == "" {
					continue
				}
				daySumBySlug[res.slug] += g.Minutes

				meta := ptStore.ByGame[res.slug]
				if meta.Name == "" {
					meta.Name = res.name
				}
				if meta.PackageName == "" {
					meta.PackageName = g.PackageName
				}
				if meta.IgdbId == "" && res.igdbID != "" {
					meta.IgdbId = res.igdbID
				}
				ptStore.ByGame[res.slug] = meta
				touched[res.slug] = true
			}
		}

		if ptStore.Daily[date] == nil {
			ptStore.Daily[date] = make(map[string]int)
		}
		for slug, mins := range daySumBySlug {
			if mins > ptStore.Daily[date][slug] {
				ptStore.Daily[date][slug] = mins
			}
		}
	}

	RecomputeAndroidPlaytimeTotals(&ptStore)

	if err := writeJSONFile(playtimePath, ptStore); err != nil {
		return daysProcessed, len(touched), err
	}

	if gamesDir != "" {
		// Only pass the touched subset into MergeAndroidTakeoutIntoGames so we
		// don't needlessly rewrite untouched historical games.
		subset := AndroidPlaytimeStore{
			ByGame: make(map[string]AndroidPlaytimeGame, len(touched)),
			Daily:  ptStore.Daily,
		}
		for slug := range touched {
			if meta, ok := ptStore.ByGame[slug]; ok {
				subset.ByGame[slug] = meta
			}
		}
		if _, err := MergeAndroidTakeoutIntoGames(gamesDir, subset, nil); err != nil {
			return daysProcessed, len(touched), err
		}
	}

	return daysProcessed, len(touched), nil
}

func lookupAndroidOverride(overrides map[string]string, pkg string) (string, bool) {
	if len(overrides) == 0 {
		return "", false
	}
	if v, ok := overrides[pkg]; ok {
		return v, true
	}
	underscored := strings.ReplaceAll(pkg, ".", "_")
	if v, ok := overrides[underscored]; ok {
		return v, true
	}
	return "", false
}
