package cmd

import (
	"errors"
	"fmt"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var retroarchScreenshotsCmd = &cobra.Command{
	Use:   "retroarch-screenshots",
	Short: "Create posts from RetroArch screenshots.",
	Long: `Create posts from RetroArch screenshots.

Scans --dir for screenshots named "<content>-YYMMDD-HHMMSS.png" and adds them
to the matching game's post for that day. Run it after "paleoplay retroarch",
which works out which game each content name is.

Automatic achievement screenshots ("<content>-cheevo-<id>.png") are skipped.
To publish one, rename it to anything that starts with the game's name and no
longer ends in "-cheevo-<id>", such as "Pokemon Snap surfing pikachu.png". Its
modification time gives the date.

Screenshots found later for a day that already has a post are added to it.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := cmd.Flag("dir").Value.String()
		tinifyApiKey := cmd.Flag("tinify-api-key").Value.String()
		maxImages, _ := cmd.Flags().GetInt("max-images")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		if !dryRun && tinifyApiKey == "" {
			return errors.New("required flag(s) \"tinify-api-key\" not set (or pass --dry-run)")
		}

		store, err := internal.LoadRetroArchPlaytime(cmd.Flag("playtime").Value.String())
		if err != nil {
			return err
		}
		games, err := internal.LoadAllGames(internal.GamesDir)
		if err != nil {
			return err
		}
		shots, duplicates, err := internal.ScanRetroArchScreenshots(dir, internal.ReadState(), store, games)
		if err != nil {
			return err
		}
		posts, err := internal.GroupRetroArchScreenshots(shots, internal.PostImagesDir)
		if err != nil {
			return err
		}
		fmt.Printf("Found %d new RetroArch screenshots in %d posts (%d duplicates)\n", len(shots), len(posts), len(duplicates))

		groups := internal.Map(posts, func(p internal.RetroArchScreenshotPost) internal.ImageGrouping { return p.Group })
		posts = posts[:len(internal.CapGroups(groups, maxImages))]

		if dryRun {
			for _, p := range posts {
				fmt.Printf("  [dry-run] Would post %s on %s (%s): %v\n", p.Post.Game, p.Post.Date, p.Post.Platform, p.Post.Images)
			}
			return nil
		}

		internal.InitTinify(tinifyApiKey)
		published := duplicates
		failed := 0
		for i, p := range posts {
			fmt.Printf("Publishing post %d of %d: %s on %s (%d images)\n", i+1, len(posts), p.Post.Game, p.Post.Date, len(p.Group.Images))
			err := compressLocalImages(p.Group.Images)
			if err == nil {
				err = internal.WritePost(p.Post)
			}
			if err != nil {
				fmt.Printf("Skipping post for %s on %s: %v\n", p.Post.Game, p.Post.Date, err)
				failed++
				continue
			}
			for _, image := range p.Group.Images {
				published = append(published, image.Screenshot)
			}
		}
		if len(published) > 0 {
			internal.WriteState(published)
		}
		fmt.Printf("Published %d posts, skipped %d\n", len(posts)-failed, failed)
		if failed > 0 {
			return fmt.Errorf("%d of %d posts could not be published", failed, len(posts))
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(retroarchScreenshotsCmd)
	retroarchScreenshotsCmd.Flags().StringP("dir", "d", "", "Directory holding RetroArch screenshots (required)")
	retroarchScreenshotsCmd.MarkFlagRequired("dir")
	retroarchScreenshotsCmd.Flags().StringP("tinify-api-key", "t", "", "The Tinify API key to use (required unless --dry-run)")
	retroarchScreenshotsCmd.Flags().String("playtime", "data/retroarch-playtime.json", "Path to the RetroArch playtime JSON written by \"paleoplay retroarch\"")
	retroarchScreenshotsCmd.Flags().Int("max-images", 100, "Maximum images to compress in one run, rounded down to whole posts (0 for no limit)")
	retroarchScreenshotsCmd.Flags().Bool("dry-run", false, "Print what would be published without calling Tinify or writing files")
}
