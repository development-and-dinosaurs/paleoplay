package internal

import (
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	// ErrPlayStoreNotFound indicates Google Play returned 404 for a package ID.
	ErrPlayStoreNotFound = errors.New("package not found on Google Play")

	playStoreBaseURL = "https://play.google.com/store/apps/details"

	// Matches Screenshot_YYYYMMDD_HHMMSS[_<suffix>] or Screenshot_YYYYMMDD-HHMMSS[_<suffix>]
	androidCompactRe = regexp.MustCompile(`(?i)^Screenshot_(\d{4})(\d{2})(\d{2})[_-](\d{2})(\d{2})(\d{2})(?:[_-](.+))?$`)
	// Matches Screenshot_YYYY-MM-DD-HH-MM-SS[-ms][_<suffix>]
	androidDashedRe = regexp.MustCompile(`(?i)^Screenshot_(\d{4})-(\d{2})-(\d{2})-(\d{2})-(\d{2})-(\d{2})(?:-\d+)?(?:[_-](.+))?$`)

	playTitleTagRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	playOgTitleRe  = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']+)["']`)

	// Common reverse-DNS roots used to detect where a fully-qualified Android
	// activity name starts after an underscore-separated package ID.
	reverseDNSRoots = map[string]bool{
		"com": true, "org": true, "net": true, "io": true, "jp": true,
		"tv": true, "eu": true, "de": true, "uk": true, "cn": true,
		"kr": true, "fr": true, "air": true, "android": true, "androidx": true,
		"unity3d": true, "google": true,
	}
)

// AndroidScreenshot represents a local Android screenshot discovered in an inbox directory.
type AndroidScreenshot struct {
	FilePath  string
	StateKey  string
	Date      time.Time
	RawPkg    string // e.g. "com_blizzard_diablo_immortal" or "Balatro"
	DottedPkg string // e.g. "com.blizzard.diablo.immortal" (empty if plain game name)
	// Query is the resolved lookup string: an override ("Balatro" or "igdb:12345"),
	// a Play Store title, or the raw game name.
	Query string
}

// ParseAndroidFilename extracts the screenshot date and package/app identifier
// from an Android screenshot filename. If the filename has no app suffix,
// parentDir (if non-empty) is used as a fallback game name.
func ParseAndroidFilename(filename string, parentDir string) (date time.Time, rawPkg string, dottedPkg string, ok bool) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp":
	default:
		return time.Time{}, "", "", false
	}

	m := matchAndroidFilename(filename)
	if m == nil {
		return time.Time{}, "", "", false
	}

	parsedDate, err := time.Parse("2006-01-02", fmt.Sprintf("%s-%s-%s", m[1], m[2], m[3]))
	if err != nil {
		return time.Time{}, "", "", false
	}

	suffix := strings.TrimSpace(m[7])
	if suffix == "" {
		if parentDir == "" || parentDir == "." {
			return time.Time{}, "", "", false
		}
		return parsedDate, parentDir, "", true
	}

	rawPkg, dottedPkg = extractPackageFromSuffix(suffix)
	if rawPkg == "" {
		return time.Time{}, "", "", false
	}
	return parsedDate, rawPkg, dottedPkg, true
}

// matchAndroidFilename returns the screenshot filename regex submatches, or nil.
// Index 7 holds the app suffix (may be empty).
func matchAndroidFilename(filename string) []string {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	if m := androidCompactRe.FindStringSubmatch(base); m != nil {
		return m
	}
	return androidDashedRe.FindStringSubmatch(base)
}

// androidFilenameSuffix returns the app suffix of a screenshot filename, if any.
func androidFilenameSuffix(filename string) string {
	if m := matchAndroidFilename(filename); m != nil {
		return strings.TrimSpace(m[7])
	}
	return ""
}

// extractPackageFromSuffix separates <package> from a trailing <activity> in
// Android screenshot suffixes such as:
//   - "com_blizzard_diablo_immortal_UnityPlayerActivity" -> ("com_blizzard_diablo_immortal", "com.blizzard.diablo.immortal")
//   - "com_tencent_mhadv_com_unity3d_player_UnityPlayerActivity" -> ("com_tencent_mhadv", "com.tencent.mhadv")
//   - "com.playstack.balatro.android_UnityPlayerActivity" -> ("com.playstack.balatro.android", "com.playstack.balatro.android")
//   - "Balatro" -> ("Balatro", "")
func extractPackageFromSuffix(suffix string) (rawPkg string, dottedPkg string) {
	// Dotted package name (e.g. "com.playstack.balatro.android_MainActivity")
	if strings.Contains(suffix, ".") {
		pkg := suffix
		if idx := strings.IndexByte(suffix, '_'); idx > 0 {
			pkg = suffix[:idx]
		}
		return pkg, pkg
	}

	tokens := strings.Split(suffix, "_")
	// Plain app name (e.g. "Balatro" or "Slay the Spire") rather than a reverse-DNS package.
	if len(tokens) < 2 || startsWithUpper(tokens[0]) || !reverseDNSRoots[strings.ToLower(tokens[0])] {
		return suffix, ""
	}

	end := len(tokens)
	for i := 1; i < len(tokens); i++ {
		tok := tokens[i]
		if tok == "" {
			continue
		}
		// Short activity class name starts with uppercase (e.g. UnityPlayerActivity, MainActivity).
		// Keep uppercase package segments like "DD" or "FFVIIEC" when another uppercase
		// activity or reverse-DNS activity prefix follows them.
		if startsWithUpper(tok) {
			nextIsActivity := i+1 < len(tokens) && (startsWithUpper(tokens[i+1]) || reverseDNSRoots[strings.ToLower(tokens[i+1])])
			if !nextIsActivity {
				end = i
				break
			}
		}
		// Fully-qualified activity class starts with a second reverse-DNS root
		// (e.g. com_tencent_mhadv_com_unity3d_player_UnityPlayerActivity).
		// Do not split on "_android_googleplay_" used in Square Enix package IDs.
		lowerTok := strings.ToLower(tok)
		if i >= 2 && i < len(tokens)-1 && reverseDNSRoots[lowerTok] {
			if lowerTok == "android" && strings.EqualFold(tokens[i+1], "googleplay") {
				continue
			}
			end = i
			break
		}
	}

	pkgTokens := tokens[:end]
	if len(pkgTokens) < 2 {
		return suffix, ""
	}
	rawPkg = strings.Join(pkgTokens, "_")
	dottedPkg = strings.Join(pkgTokens, ".")
	return rawPkg, dottedPkg
}

func startsWithUpper(s string) bool {
	return len(s) > 0 && s[0] >= 'A' && s[0] <= 'Z'
}

// LoadAndroidOverrides loads an optional YAML map of package/app name -> override
// ("Game Title", "igdb:12345", or "ignore"). Missing files return an empty map.
func LoadAndroidOverrides(path string) (map[string]string, error) {
	overrides := make(map[string]string)
	if path == "" {
		return overrides, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return overrides, nil
		}
		return nil, fmt.Errorf("could not read overrides file %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, &overrides); err != nil {
		return nil, fmt.Errorf("could not parse overrides file %s: %w", path, err)
	}
	return overrides, nil
}

// lookupOverride finds the override for a screenshot. Screenshot filenames turn
// every "." in a package ID into "_", so keys are compared with dots and
// underscores treated alike: "com.square_enix.android_googleplay.DD" matches
// "com_square_enix_android_googleplay_DD". A key also matches when it is a prefix
// of the filename's app suffix followed by an activity name, which recovers
// package segments the parser dropped. The longest matching key wins.
func lookupOverride(overrides map[string]string, suffix, rawPkg string) (string, bool) {
	normRaw := normalizePackageSeparators(rawPkg)
	normSuffix := normalizePackageSeparators(suffix)
	bestKey := ""
	for key := range overrides {
		nk := normalizePackageSeparators(key)
		if nk == "" {
			continue
		}
		matched := nk == normRaw || nk == normSuffix
		if !matched && strings.HasPrefix(normSuffix, nk+"_") {
			matched = looksLikeActivity(normSuffix[len(nk)+1:])
		}
		if !matched {
			continue
		}
		if len(key) > len(bestKey) || (len(key) == len(bestKey) && key < bestKey) {
			bestKey = key
		}
	}
	if bestKey == "" {
		return "", false
	}
	return strings.TrimSpace(overrides[bestKey]), true
}

func normalizePackageSeparators(s string) string {
	return strings.ReplaceAll(strings.TrimSpace(s), ".", "_")
}

// looksLikeActivity reports whether an underscore-separated tail starts like an
// Android activity name: an uppercase class name or a reverse-DNS root.
func looksLikeActivity(tail string) bool {
	first, _, _ := strings.Cut(tail, "_")
	return startsWithUpper(first) || reverseDNSRoots[strings.ToLower(first)]
}

var playStoreCache = make(map[string]string)

// ResolvePlayStoreTitle fetches the Google Play Store page for a dotted package ID
// and returns the game's display title. If the all-dots ID returns 404 and has 4+
// segments, it also tries joining the final two segments with an underscore.
func ResolvePlayStoreTitle(dottedPkg string) (string, error) {
	if title, ok := playStoreCache[dottedPkg]; ok {
		return title, nil
	}

	candidates := []string{dottedPkg}
	parts := strings.Split(dottedPkg, ".")
	if len(parts) >= 4 {
		alt := strings.Join(parts[:len(parts)-2], ".") + "." + parts[len(parts)-2] + "_" + parts[len(parts)-1]
		candidates = append(candidates, alt)
	}

	var lastErr error
	for _, pkg := range candidates {
		title, err := fetchPlayStoreTitle(pkg)
		if err == nil {
			playStoreCache[dottedPkg] = title
			return title, nil
		}
		lastErr = err
		if !errors.Is(err, ErrPlayStoreNotFound) {
			return "", err
		}
	}
	return "", lastErr
}

func fetchPlayStoreTitle(pkg string) (string, error) {
	u := fmt.Sprintf("%s?id=%s&hl=en&gl=US", playStoreBaseURL, url.QueryEscape(pkg))
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36")
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("could not fetch Google Play page for %s: %w", pkg, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", fmt.Errorf("%s: %w", pkg, ErrPlayStoreNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("could not fetch Google Play page for %s: status %d", pkg, resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("could not read Google Play page for %s: %w", pkg, err)
	}
	title := extractPlayStoreTitle(string(body))
	if title == "" {
		return "", fmt.Errorf("could not extract title from Google Play page for %s", pkg)
	}
	return title, nil
}

func extractPlayStoreTitle(htmlBody string) string {
	var raw string
	if m := playOgTitleRe.FindStringSubmatch(htmlBody); m != nil {
		raw = m[1]
	} else if m := playTitleTagRe.FindStringSubmatch(htmlBody); m != nil {
		raw = m[1]
	}
	if raw == "" {
		return ""
	}
	title := strings.TrimSpace(html.UnescapeString(raw))
	for _, suffix := range []string{
		" - Apps on Google Play",
		" – Apps on Google Play",
		" - Google Play",
	} {
		title = strings.TrimSuffix(title, suffix)
	}
	return strings.TrimSpace(title)
}

// ScanAndroidDir walks dir for unprocessed Android screenshots, skipping files
// already in state and returning any ignored state keys separately.
func ScanAndroidDir(dir string, state []string, overrides map[string]string) (screenshots []AndroidScreenshot, ignored []string, err error) {
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		stateKey := "android:" + filepath.ToSlash(rel)
		if slices.Contains(state, stateKey) {
			return nil
		}

		parentDir := filepath.Base(filepath.Dir(rel))
		if parentDir == "." {
			parentDir = ""
		}

		date, rawPkg, dottedPkg, ok := ParseAndroidFilename(d.Name(), parentDir)
		if !ok {
			fmt.Printf("Skipping unrecognized file %s\n", rel)
			return nil
		}

		query := ""
		if override, hasOverride := lookupOverride(overrides, androidFilenameSuffix(d.Name()), rawPkg); hasOverride {
			if strings.EqualFold(override, "ignore") {
				fmt.Printf("Ignoring %s (matched override for %s)\n", rel, rawPkg)
				ignored = append(ignored, stateKey)
				return nil
			}
			query = override
		}

		screenshots = append(screenshots, AndroidScreenshot{
			FilePath:  path,
			StateKey:  stateKey,
			Date:      date,
			RawPkg:    rawPkg,
			DottedPkg: dottedPkg,
			Query:     query,
		})
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("could not scan %s: %w", dir, err)
	}
	sort.Slice(screenshots, func(i, j int) bool {
		return screenshots[i].StateKey < screenshots[j].StateKey
	})
	return screenshots, ignored, nil
}

// GroupAndroidScreenshots groups Android screenshots by (date, resolved game key).
func GroupAndroidScreenshots(screenshots []AndroidScreenshot) []ImageGrouping {
	byDateAndGame := GroupByProperty(screenshots, func(s AndroidScreenshot) string {
		key := s.Query
		if key == "" {
			if s.DottedPkg != "" {
				key = s.DottedPkg
			} else {
				key = s.RawPkg
			}
		}
		return s.Date.Format("2006-01-02") + "|" + key
	})

	groups := make([]ImageGrouping, 0, len(byDateAndGame))
	for _, list := range byDateAndGame {
		sort.Slice(list, func(i, j int) bool {
			return list[i].StateKey < list[j].StateKey
		})
		dateStr := list[0].Date.Format("2006-01-02")
		gameKey := list[0].Query
		if gameKey == "" {
			if list[0].DottedPkg != "" {
				gameKey = list[0].DottedPkg
			} else {
				gameKey = list[0].RawPkg
			}
		}
		images := make([]Image, len(list))
		for i, s := range list {
			images[i] = Image{
				Source:     s.FilePath,
				Screenshot: s.StateKey,
			}
		}
		groups = append(groups, ImageGrouping{
			Game:   gameKey,
			Date:   dateStr,
			Images: images,
		})
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Date != groups[j].Date {
			return groups[i].Date < groups[j].Date
		}
		return groups[i].Game < groups[j].Game
	})
	return groups
}

// ImageFileName builds the output .webp filename for a post's nth image (1-based),
// using the same slug as the game's file and cover.
func ImageFileName(date, game string, number int) string {
	slug := GameSlug(game)
	if slug == "" {
		slug = "untitled"
	}
	return fmt.Sprintf("%s-%s-%d.webp", date, slug, number)
}
