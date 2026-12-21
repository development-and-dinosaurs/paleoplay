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

var androidCmd = &cobra.Command{
	Use:   "android",
	Short: "Create blog posts from local Android game screenshots.",
	Long: `Create blog posts from local Android game screenshots.

This scans a local directory of synced Android screenshots (for example pulled
via rclone from Google Drive), resolves each game via Google Play and IGDB,
compresses images to WebP through Tinify, and writes Hugo blog posts.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := cmd.Flag("dir").Value.String()
		tinifyApiKey := cmd.Flag("tinify-api-key").Value.String()
		igdbClientID := cmd.Flag("igdb-client-id").Value.String()
		igdbClientSecret := cmd.Flag("igdb-client-secret").Value.String()
		overridesPath := cmd.Flag("overrides").Value.String()
		maxImages, _ := cmd.Flags().GetInt("max-images")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		includeToday, _ := cmd.Flags().GetBool("include-today")

		if !dryRun && tinifyApiKey == "" {
			return errors.New("required flag(s) \"tinify-api-key\" not set (or pass --dry-run)")
		}

		state := internal.ReadState()
		fmt.Printf("Read %d already processed screenshots from state\n", len(state))

		overrides, err := internal.LoadAndroidOverrides(overridesPath)
		if err != nil {
			return err
		}

		screenshots, ignored, err := internal.ScanAndroidDir(dir, state, overrides)
		if err != nil {
			return err
		}
		fmt.Printf("Found %d new Android screenshots (%d ignored)\n", len(screenshots), len(ignored))

		posts := internal.GroupAndroidScreenshots(screenshots)
		fmt.Printf("Grouped %d screenshots into %d posts\n", len(screenshots), len(posts))
		if !includeToday {
			posts = internal.DeferRecentGroups(posts, time.Now())
		}
		posts = internal.CapGroups(posts, maxImages)

		internal.InitIGDB(igdbClientID, igdbClientSecret)
		if !dryRun {
			internal.InitTinify(tinifyApiKey)
		}

		published := append([]string(nil), ignored...)
		defer func() {
			if !dryRun && len(published) > 0 {
				fmt.Printf("Recording %d processed screenshots in state\n", len(published))
				internal.WriteState(published)
			}
		}()

		fmt.Printf("Publishing %d posts (dry-run=%v)\n", len(posts), dryRun)
		failed := 0
		for i := range posts {
			post := &posts[i]
			fmt.Printf("Publishing post %d of %d: %s on %s (%d images)\n",
				i+1, len(posts), post.Label(), post.Date, len(post.Images))
			if dryRun {
				postData, err := internal.BuildAndroidPost(post)
				if err != nil {
					fmt.Printf("Skipping post for %s on %s: %v\n", post.Label(), post.Date, err)
					failed++
					continue
				}
				fmt.Printf("  [dry-run] Would write content/posts/%s (game=%q, igdbId=%s, genres=%v, images=%d)\n",
					postData.FileName(), postData.Game, postData.IgdbId, postData.Genres, len(postData.Images))
				continue
			}
			keys, err := publishAndroidPost(post)
			if err != nil {
				fmt.Printf("Skipping post for %s on %s: %v\n", post.Label(), post.Date, err)
				failed++
				continue
			}
			published = append(published, keys...)
		}

		fmt.Printf("Published %d posts, skipped %d\n", len(posts)-failed, failed)
		if failed > 0 {
			return fmt.Errorf("%d of %d posts could not be published", failed, len(posts))
		}
		return nil
	},
}

// publishAndroidPost mirrors publishPost: resolve metadata first (free), then
// compress all images in parallel, then write images and post all-or-nothing.
func publishAndroidPost(group *internal.ImageGrouping) ([]string, error) {
	postData, err := internal.BuildAndroidPost(group)
	if err != nil {
		return nil, err
	}

	if err := compressLocalImages(group.Images); err != nil {
		return nil, err
	}
	if cover, err := internal.EnsureCover(postData.Game, "", postData.CoverImageID); err == nil {
		postData.Cover = cover
	}
	if err := internal.WritePost(postData); err != nil {
		return nil, err
	}
	return internal.Map(group.Images, func(i internal.Image) string { return i.Screenshot }), nil
}

// compressLocalImages compresses local images through Tinify in parallel, then
// writes them to the posts image folder once all of them have succeeded.
func compressLocalImages(images []internal.Image) error {
	compressed := make([][]byte, len(images))
	errs := make([]error, len(images))
	var wg sync.WaitGroup
	fmt.Printf("  Compressing %d images through Tinify\n", len(images))
	for i, image := range images {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tinyImage, err := internal.TinifyFile(image.Source)
			if err != nil {
				errs[i] = err
				return
			}
			compressed[i] = tinyImage
			fmt.Printf("  Compressed %s (%d bytes)\n", image.Destination, len(tinyImage))
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}

	if err := os.MkdirAll("static/images/posts/", 0777); err != nil {
		return fmt.Errorf("could not create images directory: %w", err)
	}
	for i, image := range images {
		destination := "static/images/posts/" + image.Destination
		if err := os.WriteFile(destination, compressed[i], 0777); err != nil {
			return fmt.Errorf("could not write %s: %w", destination, err)
		}
		fmt.Printf("  Wrote %s\n", destination)
	}
	return nil
}

func init() {
	rootCmd.AddCommand(androidCmd)
	androidCmd.Flags().StringP("dir", "d", "", "Local directory containing Android screenshots (required)")
	androidCmd.MarkFlagRequired("dir")
	androidCmd.Flags().StringP("tinify-api-key", "t", "", "The Tinify API key to use (required unless --dry-run)")
	androidCmd.Flags().String("igdb-client-id", "", "The Twitch/IGDB Client ID to use (required)")
	androidCmd.MarkFlagRequired("igdb-client-id")
	androidCmd.Flags().String("igdb-client-secret", "", "The Twitch/IGDB Client Secret to use (required)")
	androidCmd.MarkFlagRequired("igdb-client-secret")
	androidCmd.Flags().String("overrides", "android-overrides.yaml", "Optional YAML file mapping Android package names to IGDB titles, igdb:<id>, or ignore")
	androidCmd.Flags().Int("max-images", 100,
		"Maximum images to compress in one run, rounded down to whole posts (0 for no limit)")
	androidCmd.Flags().Bool("dry-run", false, "Resolve games and print what would be published without calling Tinify or writing files")
	androidCmd.Flags().Bool("include-today", false, "Include screenshots dated today instead of deferring them until the day is complete")
}
