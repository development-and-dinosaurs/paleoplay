package internal

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func isPlayableSteamAppType(appType string) bool {
	switch strings.ToLower(strings.TrimSpace(appType)) {
	case "", "game", "demo", "mod":
		return true
	default:
		return false
	}
}

func normalizeCompanyList(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		norm := NormalizeCompanyName(n)
		if norm != "" && !slices.Contains(out, norm) {
			out = append(out, norm)
		}
	}
	return out
}

// SyncSteamLibraryToGames ensures every played Steam game in owned has a
// corresponding data/games/<slug>.json file. Existing games matched by Steam
// App ID (including hidden games) are skipped; existing games matched by slug
// (e.g. from Android or Nintendo) get their Steam ID, platform, and playtime
// linked in place. Brand-new games are checked against Steam's store API so
// non-game tools/utilities (type != game/demo/mod) are skipped, then enriched
// with IGDB metadata and cover art.
//
// When maxNew > 0, at most maxNew new game files are created per call (most
// recently played first). Pass maxNew == 0 for unlimited.
func SyncSteamLibraryToGames(dir string, owned []OwnedGame, maxNew int) (created int, merged int, skipped int, err error) {
	existing, err := LoadAllGames(dir)
	if err != nil {
		return 0, 0, 0, err
	}
	bySteamID := make(map[string]GameFile, len(existing))
	bySlug := make(map[string]GameFile, len(existing))
	for _, g := range existing {
		if g.IDs.Steam != "" {
			bySteamID[g.IDs.Steam] = g
		}
		if g.Slug != "" {
			bySlug[g.Slug] = g
		}
	}

	var candidates []OwnedGame
	for _, o := range owned {
		if o.TotalPlaytime() > 0 {
			candidates = append(candidates, o)
		}
	}
	// Prioritize most recently played games first, then highest playtime.
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].LastPlayed != candidates[j].LastPlayed {
			return candidates[i].LastPlayed > candidates[j].LastPlayed
		}
		if candidates[i].TotalPlaytime() != candidates[j].TotalPlaytime() {
			return candidates[i].TotalPlaytime() > candidates[j].TotalPlaytime()
		}
		return candidates[i].AppID < candidates[j].AppID
	})

	mergeIntoExisting := func(g GameFile, appID string, o OwnedGame) error {
		g.IDs.Steam = appID
		if !slices.Contains(g.Platforms, "Steam") {
			g.Platforms = append(g.Platforms, "Steam")
		}
		if g.Playtime == nil {
			g.Playtime = &GamePlaytime{}
		}
		if g.Playtime.ByPlatform == nil {
			g.Playtime.ByPlatform = make(map[string]int)
		}
		g.Playtime.ByPlatform["Steam"] = o.TotalPlaytime()
		g.Playtime.DeckMinutes = o.PlaytimeDeck
		total := 0
		for _, m := range g.Playtime.ByPlatform {
			total += m
		}
		g.Playtime.Minutes = total
		if o.LastPlayed > 0 {
			d := time.Unix(o.LastPlayed, 0).UTC().Format("2006-01-02")
			if g.FirstPlayed == "" || d < g.FirstPlayed {
				g.FirstPlayed = d
			}
			if g.LastPlayed == "" || d > g.LastPlayed {
				g.LastPlayed = d
			}
		}
		if len(g.SteamTags) == 0 {
			if store, storeErr := GetGameStoreDetails(appID); storeErr == nil && len(store.Tags) > 0 {
				g.SteamTags = store.Tags
			}
		}
		if err := WriteGameFile(g); err != nil {
			return err
		}
		bySteamID[appID] = g
		bySlug[g.Slug] = g
		return nil
	}

	for _, o := range candidates {
		appID := strconv.Itoa(o.AppID)
		if appID == RetroArchSteamAppID {
			// RetroArch's time belongs to the games played in it, which the
			// retroarch command tracks, not to a game of its own.
			skipped++
			continue
		}
		if _, ok := bySteamID[appID]; ok {
			skipped++
			continue
		}

		cleanName := CleanGameName(o.Name)
		slug := GameSlug(cleanName)
		if slug == "" {
			skipped++
			continue
		}

		if g, ok := bySlug[slug]; ok {
			if g.Hidden || linkedToOtherSteamApp(g, appID, o.Name) {
				skipped++
				continue
			}
			if err := mergeIntoExisting(g, appID, o); err != nil {
				return created, merged, skipped, err
			}
			fmt.Printf("  Linked Steam app %s into %s\n", appID, GameFilePath(g.Slug))
			merged++
			continue
		}

		if maxNew > 0 && created >= maxNew {
			skipped++
			continue
		}

		details, apiErr := GetGameApiDetails(appID)
		if apiErr == nil {
			if !isPlayableSteamAppType(details.Type) {
				fmt.Printf("  Skipping non-game Steam app %s (%s, type=%s)\n", appID, cleanName, details.Type)
				skipped++
				continue
			}
			if details.Name != "" {
				if cn := CleanGameName(details.Name); cn != "" {
					cleanName = cn
					slug = GameSlug(cleanName)
				}
			}
		}
		if slug == "" {
			skipped++
			continue
		}
		// Re-check slug in case Steam store's canonical name matched an existing game.
		if g, ok := bySlug[slug]; ok {
			if g.Hidden || linkedToOtherSteamApp(g, appID, o.Name) {
				skipped++
				continue
			}
			if err := mergeIntoExisting(g, appID, o); err != nil {
				return created, merged, skipped, err
			}
			fmt.Printf("  Linked Steam app %s into %s\n", appID, GameFilePath(g.Slug))
			merged++
			continue
		}

		g := GameFile{
			Slug:       slug,
			Name:       cleanName,
			IDs:        GameIDs{Steam: appID},
			Platforms:  []string{"Steam"},
			Genres:     details.Genres,
			Developers: normalizeCompanyList(details.Developers),
			Publishers: normalizeCompanyList(details.Publishers),
			Playtime: &GamePlaytime{
				Minutes:     o.TotalPlaytime(),
				DeckMinutes: o.PlaytimeDeck,
				ByPlatform:  map[string]int{"Steam": o.TotalPlaytime()},
			},
			Paleoplay: 6,
		}
		if o.LastPlayed > 0 {
			d := time.Unix(o.LastPlayed, 0).UTC().Format("2006-01-02")
			g.FirstPlayed = d
			g.LastPlayed = d
		}

		var igdbCoverID string
		if igdb, igdbErr := GetIGDBGameBySteamID(appID, cleanName); igdbErr == nil {
			if igdb.ID > 0 {
				g.IDs.IGDB = strconv.Itoa(igdb.ID)
			}
			if igdb.Slug != "" {
				g.IDs.IGDBSlug = igdb.Slug
			}
			if len(igdb.Genres) > 0 {
				g.Genres = igdb.Genres
			}
			if len(igdb.Developers) > 0 {
				g.Developers = normalizeCompanyList(igdb.Developers)
			}
			if len(igdb.Publishers) > 0 {
				g.Publishers = normalizeCompanyList(igdb.Publishers)
			}
			if len(igdb.Franchises) > 0 {
				g.Franchises = igdb.Franchises
			} else if igdb.Franchise != "" {
				g.Franchises = []string{igdb.Franchise}
			}
			if len(igdb.Tags) > 0 {
				g.Tags = igdb.Tags
			}
			if igdb.ReleaseYear > 0 {
				g.ReleaseYear = igdb.ReleaseYear
			}
			igdbCoverID = igdb.CoverImageID
		}

		if store, storeErr := GetGameStoreDetails(appID); storeErr == nil && len(store.Tags) > 0 {
			g.SteamTags = store.Tags
		}

		if cover, coverErr := EnsureCover(cleanName, appID, igdbCoverID); coverErr == nil {
			g.Cover = cover
		}

		if err := WriteGameFile(g); err != nil {
			return created, merged, skipped, err
		}
		fmt.Printf("  Created %s (Steam %s, %dm)\n", GameFilePath(g.Slug), appID, o.TotalPlaytime())
		bySteamID[appID] = g
		bySlug[g.Slug] = g
		created++
	}

	return created, merged, skipped, nil
}

// linkedToOtherSteamApp reports whether g is already linked to a different
// Steam app. Steam sometimes ships a re-release under the original title and
// renames the original (e.g. "FINAL FANTASY VII" vs "FINAL FANTASY VII (2013)"),
// so two owned apps can resolve to the same slug. Relinking would swap the
// game's Steam ID, playtime and achievements on every sync, so the existing
// link wins and the other app is skipped.
func linkedToOtherSteamApp(g GameFile, appID, appName string) bool {
	if g.IDs.Steam == "" || g.IDs.Steam == appID {
		return false
	}
	fmt.Printf("  Skipping Steam app %s (%s): %s is already linked to Steam app %s\n", appID, appName, GameFilePath(g.Slug), g.IDs.Steam)
	return true
}
