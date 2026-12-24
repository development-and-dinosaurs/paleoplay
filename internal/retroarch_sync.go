package internal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RetroArchPlaytimeGame is the per-game summary in data/retroarch-playtime.json.
type RetroArchPlaytimeGame struct {
	Name string `json:"name"`
	// Content lists the RetroArch runtime log names matched to this game.
	Content []string `json:"content,omitempty"`
	// RAGameIDs lists the RetroAchievements games matched to this game (a
	// base set plus any subsets).
	RAGameIDs []string `json:"raGameIds,omitempty"`
	IgdbId    string   `json:"igdbId,omitempty"`
	Console   string   `json:"console,omitempty"`
	// Platform is the game-file platform the minutes are credited to: the
	// emulated console, or RetroArchPlatform when it can't be worked out.
	Platform string `json:"platform,omitempty"`
	// Minutes is the playtime credited to the game: LogMinutes when RetroArch
	// logged any, otherwise RAMinutes. RAMinutes is the most of any one set,
	// since time in a subset is also time in the base game.
	Minutes     int    `json:"minutes"`
	LogMinutes  int    `json:"logMinutes,omitempty"`
	RAMinutes   int    `json:"raMinutes,omitempty"`
	Days        int    `json:"days,omitempty"`
	FirstPlayed string `json:"firstPlayed,omitempty"`
	LastPlayed  string `json:"lastPlayed,omitempty"`
}

// RetroArchPlaytimeStore is data/retroarch-playtime.json. It has the same
// byGame/daily shape as data/android-playtime.json; daily maps a date to
// game slug to minutes played that day.
type RetroArchPlaytimeStore struct {
	ByGame map[string]RetroArchPlaytimeGame `json:"byGame"`
	Daily  map[string]map[string]int        `json:"daily"`
}

// RetroArchSyncInput is what SyncRetroArchIntoGames combines. Runtimes is nil
// when no RetroArch logs were read this run, and RAGames is nil when
// RetroAchievements was not queried; the store then keeps that source's
// previous minutes instead of dropping them.
type RetroArchSyncInput struct {
	Runtimes     []RetroArchRuntime
	RAGames      map[string]RAGameRecord
	Overrides    map[string]string
	PlaytimePath string
	GamesDir     string
	Now          time.Time
	// CountFirstRun treats the first run (no playtime file yet) like any
	// later run that finds new games: a game played since yesterday for no
	// more than a day counts as that day's play. Use it when RetroArch play
	// only started recently; otherwise lifetime totals stay out of the
	// daily log.
	CountFirstRun bool
}

// RetroArchSyncResult summarises a sync.
type RetroArchSyncResult struct {
	Games        int
	Created      int
	Ignored      int
	DeltaGames   int
	DeltaMinutes int
	HidSteamApp  bool
}

type retroTarget struct {
	slug    string
	name    string
	igdbID  string
	igdb    *IGDBGame
	ignored bool
}

type retroAgg struct {
	target      retroTarget
	content     []string
	raIDs       []string
	baseRAIDs   []string
	console     string
	cores       []string
	logMinutes  int
	raMinutes   int
	lastPlayed  time.Time
	firstUnlock int64
	lastUnlock  int64
}

// SyncRetroArchIntoGames credits RetroArch play to the games themselves. It
// matches runtime log names and RetroAchievements games to data/games files
// (by RetroAchievements ID, then IGDB ID, then slug, creating files when
// needed), records lifetime minutes and daily deltas in in.PlaytimePath, and
// writes playtime and achievements into the game files. It also hides the
// RetroArch Steam app's game file so its time isn't counted twice.
func SyncRetroArchIntoGames(in RetroArchSyncInput) (RetroArchSyncResult, error) {
	var res RetroArchSyncResult

	existing, err := LoadAllGames(in.GamesDir)
	if err != nil {
		return res, err
	}
	bySlug := make(map[string]GameFile, len(existing))
	byRA := make(map[string]string)
	byIGDB := make(map[string]string)
	for _, g := range existing {
		if g.Slug == "" {
			continue
		}
		if g.IDs.Steam == RetroArchSteamAppID && !g.Hidden {
			g.Hidden = true
			if err := WriteGameFile(g); err != nil {
				return res, err
			}
			fmt.Printf("  Hid %s: RetroArch's Steam time now goes to the games played in it\n", GameFilePath(g.Slug))
			res.HidSteamApp = true
		}
		bySlug[g.Slug] = g
		if g.IDs.RetroAchievements != "" {
			byRA[g.IDs.RetroAchievements] = g.Slug
		}
		if g.IDs.IGDB != "" {
			byIGDB[g.IDs.IGDB] = g.Slug
		}
	}

	store, hadPrev, err := loadRetroArchPlaytimeStore(in.PlaytimePath)
	if err != nil {
		return res, err
	}
	byContent := make(map[string]string)
	storeSlugs := make([]string, 0, len(store.ByGame))
	for slug := range store.ByGame {
		storeSlugs = append(storeSlugs, slug)
	}
	sort.Strings(storeSlugs)
	contentScore := make(map[string]int)
	for _, slug := range storeSlugs {
		if _, ok := bySlug[slug]; !ok {
			continue
		}
		e := store.ByGame[slug]
		score := 0
		if len(e.RAGameIDs) > 0 {
			score += 4
		}
		if e.IgdbId != "" {
			score += 2
		}
		if e.Platform != "" && e.Platform != RetroArchPlatform {
			score += 1
		}
		for _, c := range e.Content {
			key := strings.ToLower(strings.TrimSpace(c))
			if key == "" {
				continue
			}
			if _, exists := byContent[key]; !exists || score > contentScore[key] {
				byContent[key] = slug
				contentScore[key] = score
			}
		}
	}

	cache := make(map[string]retroTarget)
	resolve := func(raID, title string, keys ...string) retroTarget {
		override, hasOverride := lookupRetroOverride(in.Overrides, append(keys, raAchievementPrefix+raID)...)
		if hasOverride && strings.EqualFold(override, "ignore") {
			return retroTarget{ignored: true}
		}
		existingTarget := func(slug string) retroTarget {
			g := bySlug[slug]
			return retroTarget{slug: g.Slug, name: g.Name, igdbID: g.IDs.IGDB, ignored: g.Hidden}
		}
		if raID != "" {
			if slug, ok := byRA[raID]; ok && !hasOverride {
				return existingTarget(slug)
			}
		}
		query := CleanRetroTitle(title)
		if hasOverride && override != "" {
			query = override
		}
		if query == "" {
			return retroTarget{ignored: true}
		}
		if t, ok := cache[query]; ok {
			return t
		}
		t := retroTarget{name: query}
		if strings.HasPrefix(strings.ToLower(query), "igdb:") {
			t.name = CleanRetroTitle(title)
		}
		if IGDBConfigured() {
			if ig, igErr := GetIGDBGame(query); igErr == nil {
				if ig.ID > 0 {
					t.igdbID = strconv.Itoa(ig.ID)
					if slug, ok := byIGDB[t.igdbID]; ok {
						t = existingTarget(slug)
						cache[query] = t
						return t
					}
				}
				if ig.Name != "" {
					t.name = CleanGameName(ig.Name)
				}
				t.igdb = &ig
			}
		}
		t.slug = GameSlug(t.name)
		if _, ok := bySlug[t.slug]; ok {
			t = existingTarget(t.slug)
		}
		if t.slug == "" {
			t.ignored = true
		}
		cache[query] = t
		return t
	}

	aggs := make(map[string]*retroAgg)
	aggFor := func(t retroTarget) *retroAgg {
		a := aggs[t.slug]
		if a == nil {
			a = &retroAgg{target: t}
			aggs[t.slug] = a
		}
		return a
	}

	raIDs := make([]string, 0, len(in.RAGames))
	for id := range in.RAGames {
		raIDs = append(raIDs, id)
	}
	// Lowest ID first, so a base set is seen before its subsets.
	sort.Slice(raIDs, func(i, j int) bool {
		a, _ := strconv.Atoi(raIDs[i])
		b, _ := strconv.Atoi(raIDs[j])
		return a < b
	})
	for _, id := range raIDs {
		rec := in.RAGames[id]
		t := resolve(id, rec.Name, rec.Name)
		if t.ignored {
			res.Ignored++
			continue
		}
		a := aggFor(t)
		a.raIDs = append(a.raIDs, id)
		// Subsets are played alongside the base game, so their playtime
		// overlaps it and their achievements stay out of the game's total.
		if !isRASubset(rec.Name) {
			a.baseRAIDs = append(a.baseRAIDs, id)
		}
		a.raMinutes = max(a.raMinutes, rec.PlaytimeMinutes)
		if a.console == "" {
			a.console = rec.Console
		}
		if lp, pErr := time.Parse(retroArchTimeLayout, rec.LastPlayed); pErr == nil && lp.After(a.lastPlayed) {
			a.lastPlayed = lp
		}
		for _, u := range rec.Unlocked {
			if u.UnlockTime <= 0 {
				continue
			}
			if a.firstUnlock == 0 || u.UnlockTime < a.firstUnlock {
				a.firstUnlock = u.UnlockTime
			}
			a.lastUnlock = max(a.lastUnlock, u.UnlockTime)
		}
	}
	for _, r := range in.Runtimes {
		if r.Minutes <= 0 {
			continue
		}
		var t retroTarget
		if _, hasOverride := lookupRetroOverride(in.Overrides, r.Content, CleanRetroTitle(r.Content)); !hasOverride {
			if slug, ok := byContent[strings.ToLower(strings.TrimSpace(r.Content))]; ok {
				g := bySlug[slug]
				t = retroTarget{slug: g.Slug, name: g.Name, igdbID: g.IDs.IGDB, ignored: g.Hidden}
			}
		}
		if t.slug == "" && !t.ignored {
			t = resolve("", r.Content, r.Content, CleanRetroTitle(r.Content))
		}
		if t.ignored {
			res.Ignored++
			continue
		}
		a := aggFor(t)
		a.content = append(a.content, r.Content)
		a.cores = mergeSorted(a.cores, r.Cores)
		a.logMinutes += r.Minutes
		if r.LastPlayed.After(a.lastPlayed) {
			a.lastPlayed = r.LastPlayed
		}
	}

	prevPlatforms := make(map[string]string, len(store.ByGame))
	for slug, e := range store.ByGame {
		prevPlatforms[slug] = e.Platform
	}

	slugs := make([]string, 0, len(aggs))
	for slug := range aggs {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	now := in.Now.UTC()
	today := now.Format("2006-01-02")
	for _, slug := range slugs {
		a := aggs[slug]
		prev, existed := store.ByGame[slug]
		entry := prev
		entry.Name = a.target.name
		if a.target.igdbID != "" {
			entry.IgdbId = a.target.igdbID
		}
		if a.console != "" {
			entry.Console = a.console
		}
		entry.Platform = retroPlatform(entry.Console, a.cores, prev.Platform, bySlug[slug].Platforms)
		entry.Content = mergeSorted(entry.Content, a.content)
		entry.RAGameIDs = mergeSorted(entry.RAGameIDs, a.raIDs)
		if in.Runtimes != nil {
			entry.LogMinutes = a.logMinutes
		}
		if in.RAGames != nil {
			entry.RAMinutes = a.raMinutes
		}
		entry.Minutes = entry.RAMinutes
		if entry.LogMinutes > 0 {
			entry.Minutes = entry.LogMinutes
		}

		// Daily deltas, as for Steam: nothing on the first run, so lifetime
		// play isn't dumped on one day, and nothing when the game's source
		// switches from RetroAchievements to the logs.
		delta := 0
		switch {
		case !hadPrev && !in.CountFirstRun:
		case existed && prev.LogMinutes == 0 && entry.LogMinutes > 0 && prev.Minutes > 0:
		case existed:
			delta = entry.Minutes - prev.Minutes
		default:
			// A game seen for the first time only counts as today's play if
			// it was played since yesterday and for no more than a day.
			yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
			if entry.Minutes <= 1440 && !a.lastPlayed.IsZero() && a.lastPlayed.Format("2006-01-02") >= yesterday {
				delta = entry.Minutes
			}
		}
		if delta > 0 {
			day := today
			// Credit the day it was last played when that is in the past week.
			if lp := a.lastPlayed; !lp.IsZero() && !lp.After(now) && !lp.Before(now.AddDate(0, 0, -7)) {
				day = lp.Format("2006-01-02")
			}
			if store.Daily[day] == nil {
				store.Daily[day] = make(map[string]int)
			}
			store.Daily[day][slug] += delta
			res.DeltaGames++
			res.DeltaMinutes += delta
		}

		dates := []string{entry.FirstPlayed, entry.LastPlayed}
		if !a.lastPlayed.IsZero() {
			dates = append(dates, a.lastPlayed.Format("2006-01-02"))
		}
		if a.firstUnlock > 0 {
			dates = append(dates,
				time.Unix(a.firstUnlock, 0).UTC().Format("2006-01-02"),
				time.Unix(a.lastUnlock, 0).UTC().Format("2006-01-02"))
		}
		entry.Days = 0
		for d, bySlugMinutes := range store.Daily {
			if bySlugMinutes[slug] > 0 {
				entry.Days++
				dates = append(dates, d)
			}
		}
		entry.FirstPlayed, entry.LastPlayed = dateRange(dates)
		store.ByGame[slug] = entry
	}

	if err := writeJSONFile(in.PlaytimePath, store); err != nil {
		return res, err
	}

	for _, slug := range slugs {
		a := aggs[slug]
		entry := store.ByGame[slug]
		g, ok := bySlug[slug]
		if !ok {
			g = GameFile{Slug: slug, Name: a.target.name, Paleoplay: PaleoplayVersion}
			if a.target.igdb != nil {
				applyIGDBToNewGame(&g, *a.target.igdb)
			}
			res.Created++
		}
		if g.Hidden {
			continue
		}
		platform := entry.Platform
		// Drop minutes credited to another platform on an earlier run
		// (including the RetroArch fallback) before crediting this one.
		for _, old := range []string{prevPlatforms[slug], RetroArchPlatform} {
			if old == "" || old == platform {
				continue
			}
			if g.Playtime != nil {
				delete(g.Playtime.ByPlatform, old)
			}
			if old == RetroArchPlatform {
				g.Platforms = slices.DeleteFunc(g.Platforms, func(p string) bool { return p == old })
			}
		}
		if !slices.Contains(g.Platforms, platform) {
			g.Platforms = append(g.Platforms, platform)
		}
		if len(a.baseRAIDs) > 0 && (g.IDs.RetroAchievements == "" || !slices.Contains(a.baseRAIDs, g.IDs.RetroAchievements) && slices.Contains(a.raIDs, g.IDs.RetroAchievements)) {
			// The base set's ID, also replacing a subset's.
			g.IDs.RetroAchievements = a.baseRAIDs[0]
		}
		if g.IDs.IGDB == "" && entry.IgdbId != "" {
			g.IDs.IGDB = entry.IgdbId
		}
		if entry.Minutes > 0 {
			if g.Playtime == nil {
				g.Playtime = &GamePlaytime{}
			}
			if g.Playtime.ByPlatform == nil {
				g.Playtime.ByPlatform = make(map[string]int)
			}
			g.Playtime.ByPlatform[platform] = entry.Minutes
			total := 0
			for _, m := range g.Playtime.ByPlatform {
				total += m
			}
			g.Playtime.Minutes = total
		}
		g.FirstPlayed, g.LastPlayed = dateRange([]string{g.FirstPlayed, g.LastPlayed, entry.FirstPlayed, entry.LastPlayed})
		if in.RAGames != nil && len(a.baseRAIDs) > 0 {
			mergeRAAchievements(&g, a.baseRAIDs, in.RAGames)
		}
		if err := WriteGameFile(g); err != nil {
			return res, err
		}
		res.Games++
	}
	return res, nil
}

// mergeRAAchievements replaces a game's RetroAchievements unlocks with those
// from raIDs' records (base sets only, not subsets), keeping unlocks from
// every other platform.
func mergeRAAchievements(g *GameFile, raIDs []string, records map[string]RAGameRecord) {
	var raUnlocked []UnlockedAchievement
	raTotal := 0
	var latest int64
	for _, id := range raIDs {
		rec := records[id]
		raTotal += rec.Total
		raUnlocked = append(raUnlocked, rec.Unlocked...)
		for _, u := range rec.Unlocked {
			latest = max(latest, u.UnlockTime)
		}
	}
	if raTotal == 0 && len(raUnlocked) == 0 {
		return
	}

	var others []UnlockedAchievement
	if g.Achievements != nil {
		for _, u := range g.Achievements.Unlocked {
			if !strings.HasPrefix(u.ID, raAchievementPrefix) {
				others = append(others, u)
			}
		}
	}
	unlocked := append(others, raUnlocked...)
	sort.SliceStable(unlocked, func(i, j int) bool { return unlocked[i].UnlockTime < unlocked[j].UnlockTime })

	rec := &GameAchievementsRecord{UnlockedCount: len(unlocked), Unlocked: unlocked}
	if len(others) == 0 && g.IDs.Steam == "" {
		// RetroAchievements is the game's only achievement source.
		rec.Total = raTotal
		if raTotal > 0 && len(raUnlocked) >= raTotal {
			rec.PerfectedAt = latest
		}
	} else {
		// Steam or console achievements own the total; keep theirs.
		if g.Achievements != nil {
			rec.Total = g.Achievements.Total
			rec.PerfectedAt = g.Achievements.PerfectedAt
			rec.LastPlaytimeMinutes = g.Achievements.LastPlaytimeMinutes
		}
		rec.Total = max(rec.Total, len(unlocked))
	}
	g.Achievements = rec
}

// applyIGDBToNewGame fills a new game file's IDs and metadata from IGDB.
func applyIGDBToNewGame(g *GameFile, ig IGDBGame) {
	if ig.ID > 0 {
		g.IDs.IGDB = strconv.Itoa(ig.ID)
	}
	g.IDs.IGDBSlug = ig.Slug
	g.Genres = ig.Genres
	g.Developers = normalizeCompanyList(ig.Developers)
	g.Publishers = normalizeCompanyList(ig.Publishers)
	if len(ig.Franchises) > 0 {
		g.Franchises = ig.Franchises
	} else if ig.Franchise != "" {
		g.Franchises = []string{ig.Franchise}
	}
	g.Tags = ig.Tags
	g.ReleaseYear = ig.ReleaseYear
	if cover, err := EnsureCover(g.Name, "", ig.CoverImageID); err == nil {
		g.Cover = cover
	}
}

// lookupRetroOverride finds an override by any of keys, ignoring case.
// Keys are runtime log names, cleaned titles, RetroAchievements titles and
// "ra:<game id>".
func lookupRetroOverride(overrides map[string]string, keys ...string) (string, bool) {
	if len(overrides) == 0 {
		return "", false
	}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" || k == raAchievementPrefix {
			continue
		}
		for ok, v := range overrides {
			if strings.EqualFold(strings.TrimSpace(ok), k) {
				return strings.TrimSpace(v), true
			}
		}
	}
	return "", false
}

func loadRetroArchPlaytimeStore(path string) (RetroArchPlaytimeStore, bool, error) {
	store := RetroArchPlaytimeStore{
		ByGame: make(map[string]RetroArchPlaytimeGame),
		Daily:  make(map[string]map[string]int),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return store, false, nil
		}
		return store, false, fmt.Errorf("could not read %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &store); err != nil {
		return store, false, fmt.Errorf("could not parse %s: %w", path, err)
	}
	if store.ByGame == nil {
		store.ByGame = make(map[string]RetroArchPlaytimeGame)
	}
	if store.Daily == nil {
		store.Daily = make(map[string]map[string]int)
	}
	return store, true, nil
}

// mergeSorted returns the sorted union of a and b without duplicates.
func mergeSorted(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// dateRange returns the earliest and latest non-empty YYYY-MM-DD dates.
func dateRange(dates []string) (first, last string) {
	for _, d := range dates {
		if d == "" {
			continue
		}
		if first == "" || d < first {
			first = d
		}
		if d > last {
			last = d
		}
	}
	return first, last
}
