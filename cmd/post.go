package cmd

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var postCmd = &cobra.Command{
	Use:   "post",
	Short: "Create a blog post for each screenshot specified.",
	Long: `Create a blog post for each screenshot specified.
	
This will pull screenshots from Steam, run them through the Tinify API to
compress and resize them for web hosting, and create a Hugo style blog post
for each one with the name of the game and the date of the screenshot.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		user := cmd.Flag("user").Value.String()
		tinifyApiKey := cmd.Flag("tinify-api-key").Value.String()
		steamApiKey := cmd.Flag("steam-api-key").Value.String()
		igdbClientID := cmd.Flag("igdb-client-id").Value.String()
		igdbClientSecret := cmd.Flag("igdb-client-secret").Value.String()
		if igdbClientID == "" {
			igdbClientID = os.Getenv("IGDB_CLIENT_ID")
		}
		if igdbClientSecret == "" {
			igdbClientSecret = os.Getenv("IGDB_CLIENT_SECRET")
		}
		maxImages, _ := cmd.Flags().GetInt("max-images")
		state := internal.ReadState()
		fmt.Printf("Read %d already processed screenshots from state\n", len(state))
		internal.InitSteamApi(steamApiKey)
		internal.InitSteam(state)
		if igdbClientID != "" && igdbClientSecret != "" {
			internal.InitIGDB(igdbClientID, igdbClientSecret)
		}
		screenshots, err := internal.PullPublicScreenshots(user)
		if err != nil {
			return err
		}
		posts := internal.GroupScreenshots(screenshots)
		fmt.Printf("Grouped %d screenshots into %d posts\n", len(screenshots), len(posts))
		posts = internal.DeferRecentGroups(posts, time.Now())
		posts = internal.CapGroups(posts, maxImages)
		internal.InitTinify(tinifyApiKey)
		// Deferred so whatever did publish is still recorded if a later post
		// takes the process down, rather than the whole run being repeated.
		var published []string
		defer func() {
			fmt.Printf("Recording %d published screenshots in state\n", len(published))
			internal.WriteState(published)
		}()
		fmt.Printf("Publishing %d posts\n", len(posts))
		failed := 0
		for i, post := range posts {
			fmt.Printf("Publishing post %d of %d: %s on %s (%d images)\n",
				i+1, len(posts), post.SteamId, post.Date, len(post.Images))
			urls, err := publishPost(post)
			if errors.Is(err, internal.ErrUnknownApp) {
				// Not a game (a screenshot taken in the Steam client, say), so
				// record it as done rather than retrying it every single run.
				fmt.Printf("Skipping %s on %s: no Steam store entry, marking as processed\n", post.SteamId, post.Date)
				published = append(published, internal.Map(post.Images,
					func(i internal.Image) string { return i.Screenshot })...)
				continue
			}
			if err != nil {
				fmt.Printf("Skipping post for %s on %s: %v\n", post.SteamId, post.Date, err)
				failed++
				continue
			}
			published = append(published, urls...)
		}
		fmt.Printf("Published %d posts, skipped %d\n", len(posts)-failed, failed)
		if failed > 0 {
			return fmt.Errorf("%d of %d posts could not be published", failed, len(posts))
		}
		return nil
	},
}

// publishPost compresses every image in the group, writes them, and then writes
// the post. A group is all or nothing: if any image fails, the post is not
// written and none of its screenshots are recorded, so the next run retries the
// whole group rather than leaving a post with images missing from it.
func publishPost(group internal.ImageGrouping) ([]string, error) {
	// Fetch metadata first: it is free and tells us whether a post is even
	// buildable, whereas compressing spends Tinify credits we cannot get back.
	postData, err := internal.BuildPost(group)
	if err != nil {
		return nil, err
	}
	images := make([][]byte, len(group.Images))
	errs := make([]error, len(group.Images))
	var wg sync.WaitGroup
	fmt.Printf("  Compressing %d images through Tinify\n", len(group.Images))
	for i, image := range group.Images {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tinyImage, err := internal.Tinify(image.Source)
			if err != nil {
				errs[i] = err
				return
			}
			images[i] = tinyImage
			fmt.Printf("  Compressed %s (%d bytes)\n", image.Destination, len(tinyImage))
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if err := os.MkdirAll("static/images/posts/", 0777); err != nil {
		return nil, fmt.Errorf("could not create images directory: %w", err)
	}
	for i, image := range group.Images {
		destination := "static/images/posts/" + image.Destination
		if err := os.WriteFile(destination, images[i], 0777); err != nil {
			return nil, fmt.Errorf("could not write %s: %w", destination, err)
		}
		fmt.Printf("  Wrote %s\n", destination)
	}
	if cover, err := internal.EnsureCover(postData.Game, postData.SteamId, postData.CoverImageID); err == nil {
		postData.Cover = cover
	}
	if err := internal.WritePost(postData); err != nil {
		return nil, err
	}
	return internal.Map(group.Images, func(i internal.Image) string { return i.Screenshot }), nil
}

func init() {
	rootCmd.AddCommand(postCmd)
	postCmd.Flags().StringP("user", "u", "", "The Steam user to pull screenshots for (required)")
	postCmd.MarkFlagRequired("user")
	postCmd.Flags().StringP("tinify-api-key", "t", "", "The Tinify API key to use (required)")
	postCmd.MarkFlagRequired("tinify-api-key")
	postCmd.Flags().StringP("steam-api-key", "s", "", "The Steam Web API key to use (required)")
	postCmd.MarkFlagRequired("steam-api-key")
	postCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID for curated genres, franchises, and tags (falls back to IGDB_CLIENT_ID)")
	postCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
	postCmd.Flags().Int("max-images", 100,
		"Maximum images to compress in one run, rounded down to whole posts (0 for no limit)")
}
