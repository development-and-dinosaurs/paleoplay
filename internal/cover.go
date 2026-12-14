package internal

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

var (
	steamCoverBaseURL = "https://shared.fastly.steamstatic.com/store_item_assets/steam/apps"
	igdbCoverBaseURL  = "https://images.igdb.com/igdb/image/upload"

	// coverMissCache avoids re-trying cover downloads for the same game within
	// a single run (for example across dozens of posts during augment).
	coverMissCache = make(map[string]bool)
)

// ErrCoverNotFound means none of the candidate cover URLs returned an image.
var ErrCoverNotFound = errors.New("cover art not found")

// ResetCoverCache clears the in-memory cover miss cache (intended for tests).
func ResetCoverCache() {
	coverMissCache = make(map[string]bool)
}

// coverCandidateURLs returns vertical box-art URLs in preference order:
// IGDB's 3:4 cover art first, then Steam's 600x900 library portrait as fallback.
func coverCandidateURLs(steamID, igdbCoverImageID string) []string {
	var urls []string
	if igdbCoverImageID != "" {
		urls = append(urls,
			fmt.Sprintf("%s/t_cover_big_2x/%s.jpg", igdbCoverBaseURL, igdbCoverImageID),
			fmt.Sprintf("%s/t_cover_big/%s.jpg", igdbCoverBaseURL, igdbCoverImageID),
		)
	}
	if steamID != "" {
		urls = append(urls,
			fmt.Sprintf("%s/%s/library_600x900_2x.jpg", steamCoverBaseURL, steamID),
			fmt.Sprintf("%s/%s/library_600x900.jpg", steamCoverBaseURL, steamID),
			fmt.Sprintf("%s/%s/library_capsule.jpg", steamCoverBaseURL, steamID),
		)
	}
	return urls
}

// EnsureCover ensures a local vertical cover image exists at
// static/images/covers/<slug>.jpg and returns the site-relative path
// ("images/covers/<slug>.jpg"). If the file already exists on disk it is
// reused without making any network requests.
func EnsureCover(game, steamID, igdbCoverImageID string) (string, error) {
	slug := GameSlug(game)
	if slug == "" {
		return "", fmt.Errorf("cannot derive cover slug for %q", game)
	}
	relPath := "images/covers/" + slug + ".jpg"
	diskPath := filepath.Join("static", relPath)

	if info, err := os.Stat(diskPath); err == nil && info.Size() > 0 {
		return relPath, nil
	}
	if coverMissCache[slug] {
		return "", ErrCoverNotFound
	}

	candidates := coverCandidateURLs(steamID, igdbCoverImageID)
	if len(candidates) == 0 {
		coverMissCache[slug] = true
		return "", ErrCoverNotFound
	}

	for _, u := range candidates {
		data, ok := downloadImage(u)
		if !ok {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(diskPath), 0777); err != nil {
			return "", fmt.Errorf("could not create covers directory: %w", err)
		}
		if err := os.WriteFile(diskPath, data, 0666); err != nil {
			return "", fmt.Errorf("could not write %s: %w", diskPath, err)
		}
		fmt.Printf("  Cached cover %s (%d bytes)\n", diskPath, len(data))
		return relPath, nil
	}

	coverMissCache[slug] = true
	return "", ErrCoverNotFound
}

func downloadImage(u string) ([]byte, bool) {
	resp, err := httpClient.Get(u)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.HasPrefix(ct, "image/") {
		return nil, false
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	return data, true
}
