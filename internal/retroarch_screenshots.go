package internal

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// PostImagesDir is where post images are written, relative to the gamelog.
const PostImagesDir = "static/images/posts"

var (
	// RetroArch names screenshots "<content>-YYMMDD-HHMMSS.png".
	retroShotDateRe = regexp.MustCompile(`^(.+)-(\d{6}-\d{6})$`)
	// Automatic achievement screenshots are "<content>-cheevo-<id>.png".
	retroCheevoRe = regexp.MustCompile(`(?i)-cheevo-\d+$`)
)

// RetroArchScreenshot is a screenshot matched to the game it was taken in.
type RetroArchScreenshot struct {
	FilePath string
	StateKey string
	Taken    time.Time
	Game     GameFile
	Platform string
}

// RetroArchScreenshotPost is one game's new screenshots for one day.
type RetroArchScreenshotPost struct {
	Group ImageGrouping
	Post  PostData
}

// retroShotMatcher finds the game a screenshot's file name refers to, using
// the games the playtime sync has already matched, then other game files.
type retroShotMatcher struct {
	games     map[string]GameFile
	platforms map[string]string
	// names maps the slug of each known content name and title to a game slug.
	names map[string]string
}

func newRetroShotMatcher(store RetroArchPlaytimeStore, games []GameFile) retroShotMatcher {
	m := retroShotMatcher{
		games:     make(map[string]GameFile, len(games)),
		platforms: make(map[string]string),
		names:     make(map[string]string),
	}
	for _, g := range games {
		m.games[g.Slug] = g
	}
	slugs := make([]string, 0, len(store.ByGame))
	for slug := range store.ByGame {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		if _, ok := m.games[slug]; !ok {
			continue
		}
		e := store.ByGame[slug]
		m.platforms[slug] = e.Platform
		names := []string{e.Name}
		for _, c := range e.Content {
			names = append(names, c, CleanRetroTitle(c))
		}
		for _, n := range names {
			if key := GameSlug(n); key != "" {
				m.names[key] = slug
			}
		}
	}
	return m
}

// match looks name up exactly. With allowPrefix (hand-renamed files) it also
// accepts a known name followed by other words; the longest known name wins.
func (m retroShotMatcher) match(name string, allowPrefix bool) (GameFile, bool) {
	key, cleaned := GameSlug(name), GameSlug(CleanRetroTitle(name))
	for _, k := range []string{key, cleaned} {
		if slug, ok := m.names[k]; ok {
			return m.games[slug], true
		}
	}
	if g, ok := m.games[cleaned]; ok && cleaned != "" {
		return g, true
	}
	if !allowPrefix {
		return GameFile{}, false
	}
	best := ""
	for known := range m.names {
		if len(known) > len(best) && strings.HasPrefix(key, known+"-") {
			best = known
		}
	}
	if best == "" {
		return GameFile{}, false
	}
	return m.games[m.names[best]], true
}

// ScanRetroArchScreenshots finds screenshots in dir that aren't in state yet
// and matches them to games. Automatic achievement screenshots are skipped
// until they are renamed. A renamed file has no date in its name, so its
// modification time is used.
//
// The inbox keeps a file's old copy when it is renamed on the PC, so files
// with identical contents count as one screenshot. The state keys of the
// extra copies are returned as duplicates.
func ScanRetroArchScreenshots(dir string, state []string, store RetroArchPlaytimeStore, games []GameFile) (shots []RetroArchScreenshot, duplicates []string, err error) {
	matcher := newRetroShotMatcher(store, games)
	seen := make(map[[sha256.Size]byte]bool)
	type candidate struct {
		path, key, base string
		sum             [sha256.Size]byte
		modified        time.Time
	}
	var candidates []candidate

	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		ext := strings.ToLower(filepath.Ext(path))
		if d.IsDir() || !slices.Contains([]string{".png", ".jpg", ".jpeg", ".webp"}, ext) {
			return nil
		}
		base := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
		if retroCheevoRe.MatchString(base) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		key := "retroarch:" + filepath.ToSlash(rel)
		if slices.Contains(state, key) {
			seen[sum] = true
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		candidates = append(candidates, candidate{path, key, base, sum, info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("could not scan %s: %w", dir, err)
	}

	for _, c := range candidates {
		if seen[c.sum] {
			duplicates = append(duplicates, c.key)
			continue
		}
		name, taken, dated := c.base, c.modified, false
		if m := retroShotDateRe.FindStringSubmatch(c.base); m != nil {
			if t, pErr := time.Parse("060102-150405", m[2]); pErr == nil {
				name, taken, dated = m[1], t, true
			}
		}
		game, ok := matcher.match(name, !dated)
		if !ok {
			fmt.Printf("Skipping %s: no RetroArch game matches its name\n", c.key)
			continue
		}
		if game.Hidden {
			continue
		}
		seen[c.sum] = true
		platform := matcher.platforms[game.Slug]
		if platform == "" {
			platform = retroPlatform("", nil, "", game.Platforms)
		}
		shots = append(shots, RetroArchScreenshot{
			FilePath: c.path,
			StateKey: c.key,
			Taken:    taken,
			Game:     game,
			Platform: platform,
		})
	}
	return shots, duplicates, nil
}

// GroupRetroArchScreenshots groups screenshots into one post per game and
// day, oldest first. Image numbers continue after any the game already has
// for that day, so screenshots added later join the post instead of
// overwriting its images.
func GroupRetroArchScreenshots(shots []RetroArchScreenshot, imagesDir string) ([]RetroArchScreenshotPost, error) {
	byDay := GroupByProperty(shots, func(s RetroArchScreenshot) string {
		return s.Taken.Format("2006-01-02") + "|" + s.Game.Slug
	})
	keys := make([]string, 0, len(byDay))
	for k := range byDay {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	posts := make([]RetroArchScreenshotPost, 0, len(keys))
	for _, k := range keys {
		list := byDay[k]
		sort.Slice(list, func(i, j int) bool {
			if !list[i].Taken.Equal(list[j].Taken) {
				return list[i].Taken.Before(list[j].Taken)
			}
			return list[i].StateKey < list[j].StateKey
		})
		game, date := list[0].Game, list[0].Taken.Format("2006-01-02")
		p := RetroArchScreenshotPost{
			Group: ImageGrouping{Game: game.Name, Date: date},
			Post: PostData{
				Date:     date,
				Game:     game.Name,
				SteamId:  game.IDs.Steam,
				IgdbId:   game.IDs.IGDB,
				Platform: list[0].Platform,
			},
		}
		number := 1
		for _, s := range list {
			for {
				taken, err := postImageTaken(game, imagesDir, ImageFileName(date, game.Slug, number))
				if err != nil {
					return nil, err
				}
				if !taken {
					break
				}
				number++
			}
			destination := ImageFileName(date, game.Slug, number)
			number++
			p.Group.Images = append(p.Group.Images, Image{Source: s.FilePath, Destination: destination, Screenshot: s.StateKey})
			p.Post.Images = append(p.Post.Images, "images/posts/"+destination)
		}
		posts = append(posts, p)
	}
	return posts, nil
}

// postImageTaken reports whether an image name is already on disk or used by
// one of the game's sessions.
func postImageTaken(game GameFile, imagesDir, name string) (bool, error) {
	for _, s := range game.Sessions {
		if slices.Contains(s.Images, "images/posts/"+name) {
			return true, nil
		}
	}
	_, err := os.Stat(filepath.Join(imagesDir, name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// LoadRetroArchPlaytime reads data/retroarch-playtime.json. A missing file
// gives an empty store.
func LoadRetroArchPlaytime(path string) (RetroArchPlaytimeStore, error) {
	store, _, err := loadRetroArchPlaytimeStore(path)
	return store, err
}
