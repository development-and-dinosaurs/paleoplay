package internal

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RetroArchSteamAppID is the Steam app ID of RetroArch. Steam books every
// minute played in RetroArch against this app, so Paleoplay hides it and
// credits the time to the games themselves instead.
const RetroArchSteamAppID = "1118310"

// RetroArchPlatform is the fallback platform for RetroArch play in game
// files when the emulated console can't be worked out. Play is normally
// credited to the console itself (see retroPlatform).
const RetroArchPlatform = "RetroArch"

// retroArchTimeLayout is the layout of last_played in runtime logs and of
// dates in the RetroAchievements API.
const retroArchTimeLayout = "2006-01-02 15:04:05"

// RetroArchRuntime is the combined runtime for one piece of content, read
// from RetroArch's .lrtl runtime logs.
type RetroArchRuntime struct {
	// Content is the log's file name without .lrtl: the content's file name,
	// e.g. "Legend of Zelda, The - A Link to the Past (USA)".
	Content    string
	Minutes    int
	LastPlayed time.Time
	// Cores lists the cores with per-core logs for the content (the log's
	// folder name, e.g. "Gambatte"), which hint at the emulated console.
	Cores []string
}

type rawRuntimeLog struct {
	Runtime    string `json:"runtime"`
	LastPlayed string `json:"last_played"`
}

// ParseRuntimeLog reads one .lrtl runtime log. RetroArch writes runtime as
// H:MM:SS (hours can exceed 24) and last_played as local "YYYY-MM-DD HH:MM:SS".
func ParseRuntimeLog(path string) (minutes int, lastPlayed time.Time, err error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	var l rawRuntimeLog
	if err := json.Unmarshal(raw, &l); err != nil {
		return 0, time.Time{}, fmt.Errorf("could not parse %s: %w", path, err)
	}
	parts := strings.Split(strings.TrimSpace(l.Runtime), ":")
	if len(parts) != 3 {
		return 0, time.Time{}, fmt.Errorf("could not parse runtime %q in %s", l.Runtime, path)
	}
	var hms [3]int
	for i, p := range parts {
		n, convErr := strconv.Atoi(p)
		if convErr != nil || n < 0 {
			return 0, time.Time{}, fmt.Errorf("could not parse runtime %q in %s", l.Runtime, path)
		}
		hms[i] = n
	}
	seconds := hms[0]*3600 + hms[1]*60 + hms[2]
	minutes = (seconds + 30) / 60
	if lp := strings.TrimSpace(l.LastPlayed); lp != "" {
		if t, pErr := time.Parse(retroArchTimeLayout, lp); pErr == nil {
			lastPlayed = t
		}
	}
	return minutes, lastPlayed, nil
}

// ScanRetroArchLogs walks dir for .lrtl runtime logs and returns the runtime
// per content name, sorted by content.
//
// RetroArch keeps logs under playlists/logs/, either aggregated
// (logs/<content>.lrtl) or per core (logs/<core>/<content>.lrtl), and can
// write both. dir may hold the logs folders of several devices; each folder
// named "logs" (or dir itself) is treated as one device. Within a device an
// aggregated log wins over per-core logs for the same content, which avoids
// counting the same session twice, and per-core logs for different cores are
// summed. Runtimes from different devices are summed.
func ScanRetroArchLogs(dir string) ([]RetroArchRuntime, error) {
	type deviceContent struct {
		aggregate  *RetroArchRuntime
		perCore    RetroArchRuntime
		hasPerCore bool
	}
	// device root -> content -> runtimes
	devices := make(map[string]map[string]*deviceContent)

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(path), ".lrtl") {
			return nil
		}
		minutes, lastPlayed, err := ParseRuntimeLog(path)
		if err != nil {
			fmt.Printf("  Skipping %s: %v\n", path, err)
			return nil
		}
		content := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		parent := filepath.Dir(path)
		root := retroArchLogsRoot(dir, parent)
		if devices[root] == nil {
			devices[root] = make(map[string]*deviceContent)
		}
		dc := devices[root][content]
		if dc == nil {
			dc = &deviceContent{}
			devices[root][content] = dc
		}
		if parent == root {
			dc.aggregate = &RetroArchRuntime{Content: content, Minutes: minutes, LastPlayed: lastPlayed}
			return nil
		}
		dc.hasPerCore = true
		dc.perCore.Content = content
		dc.perCore.Cores = append(dc.perCore.Cores, filepath.Base(parent))
		dc.perCore.Minutes += minutes
		if lastPlayed.After(dc.perCore.LastPlayed) {
			dc.perCore.LastPlayed = lastPlayed
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("could not scan RetroArch logs in %s: %w", dir, err)
	}

	byContent := make(map[string]*RetroArchRuntime)
	for _, contents := range devices {
		for content, dc := range contents {
			r := dc.perCore
			if dc.aggregate != nil {
				r = *dc.aggregate
			} else if !dc.hasPerCore {
				continue
			}
			total := byContent[content]
			if total == nil {
				total = &RetroArchRuntime{Content: content}
				byContent[content] = total
			}
			total.Minutes += r.Minutes
			// Cores come from the per-core logs even when the aggregate wins.
			total.Cores = mergeSorted(total.Cores, dc.perCore.Cores)
			if r.LastPlayed.After(total.LastPlayed) {
				total.LastPlayed = r.LastPlayed
			}
		}
	}
	out := make([]RetroArchRuntime, 0, len(byContent))
	for _, r := range byContent {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Content < out[j].Content })
	return out, nil
}

// retroArchLogsRoot returns the nearest folder named "logs" at or above
// parent (stopping at dir), or dir when there is none.
func retroArchLogsRoot(dir, parent string) string {
	cleanDir := filepath.Clean(dir)
	for p := filepath.Clean(parent); ; p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), "logs") {
			return p
		}
		if p == cleanDir || p == filepath.Dir(p) {
			return cleanDir
		}
	}
}

var (
	// "(USA)", "(Rev 1)", "[!]", "[T+Eng]" and similar ROM-set tags.
	romTagRe = regexp.MustCompile(`\s*(\([^)]*\)|\[[^\]]*\])`)
	// A trailing ROM, disc image or archive extension such as ".sfc" or ".zip".
	romExtRe = regexp.MustCompile(`(?i)\.(zip|7z|sfc|smc|nes|fds|gb|gbc|gba|nds|n64|z64|v64|md|gen|smd|32x|sms|gg|pce|a26|a78|lnx|ws|wsc|ngp|ngc|vb|bin|cue|iso|chd|pbp|cso|rvz|m3u)$`)
	// RetroAchievements markers such as "~Hack~ " or "~Homebrew~ ".
	raMarkerRe = regexp.MustCompile(`~[^~]*~\s*`)
	// Leading contest/ID prefixes such as "1278 - " in "[SHC] [contest2025] 1278 - ...".
	leadingNumPrefixRe = regexp.MustCompile(`^\d+\s+-\s+`)
	// Trailing version suffixes such as " v1-3" or " v1.0".
	trailingVersionRe = regexp.MustCompile(`(?i)\s+v\d+(?:[._-]\d+)*$`)
	// "Legend of Zelda, The" followed by an optional subtitle.
	trailingArticleRe = regexp.MustCompile(`^(.+?), (The|A|An)(\s*(?:[:\-].*)?)$`)
)

// CleanRetroTitle turns a ROM file name or RetroAchievements title into a
// plain game title for matching and IGDB lookups:
//
//	"Legend of Zelda, The - A Link to the Past (USA).sfc" -> "The Legend of Zelda: A Link to the Past"
//	"~Hack~ Super Mario World [Subset - Bonus]"           -> "Super Mario World"
//	"Pokemon Red Version | Pokemon Blue Version"           -> "Pokemon Red Version"
//	"Hatsune_Miku_Bomb_Squad_v1-3"                         -> "Hatsune Miku Bomb Squad"
func CleanRetroTitle(s string) string {
	s = strings.TrimSpace(s)
	s = romExtRe.ReplaceAllString(s, "")
	if first, _, ok := strings.Cut(s, " | "); ok {
		s = first
	}
	s = raMarkerRe.ReplaceAllString(s, "")
	s = romTagRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
	s = leadingNumPrefixRe.ReplaceAllString(s, "")
	s = trailingVersionRe.ReplaceAllString(s, "")
	// No-Intro names use " - " where the title has a colon.
	s = strings.ReplaceAll(s, " - ", ": ")
	if m := trailingArticleRe.FindStringSubmatch(s); m != nil {
		s = m[2] + " " + m[1] + m[3]
	}
	return CleanGameName(s)
}
