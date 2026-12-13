package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var takeoutCmd = &cobra.Command{
	Use:   "takeout",
	Short: "Import Android playtime and achievements from a Google Play Games Takeout zip.",
	Long: `Import Android playtime and achievements from a Google Play Games Takeout zip.

Reads the newest Takeout zip in --dir (or a specific --zip), resolves Android
package names via overrides, Google Play, and IGDB, and writes:
  - data/android-playtime.json (per-game totals + daily minutes)
  - data/android-achievements.json (unlocked achievements with timestamps)

Pass --backfill to also create backfill posts for Android games not yet in
content/posts/.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		zipPath := cmd.Flag("zip").Value.String()
		dir := cmd.Flag("dir").Value.String()
		overridesPath := cmd.Flag("overrides").Value.String()
		playtimeOut := cmd.Flag("playtime-output").Value.String()
		achOut := cmd.Flag("achievements-output").Value.String()
		backfill, _ := cmd.Flags().GetBool("backfill")
		minHours, _ := cmd.Flags().GetFloat64("min-hours")

		igdbClientID := cmd.Flag("igdb-client-id").Value.String()
		if igdbClientID == "" {
			igdbClientID = os.Getenv("IGDB_CLIENT_ID")
		}
		igdbClientSecret := cmd.Flag("igdb-client-secret").Value.String()
		if igdbClientSecret == "" {
			igdbClientSecret = os.Getenv("IGDB_CLIENT_SECRET")
		}
		if igdbClientID != "" && igdbClientSecret != "" {
			internal.InitIGDB(igdbClientID, igdbClientSecret)
		}

		if zipPath == "" {
			if dir == "" {
				return errors.New("specify either --zip or --dir containing Google Takeout zip files")
			}
			var err error
			zipPath, err = internal.FindLatestTakeoutZip(dir)
			if err != nil {
				return err
			}
		}

		fmt.Printf("Parsing Google Takeout archive: %s\n", zipPath)
		overrides, err := internal.LoadAndroidOverrides(overridesPath)
		if err != nil {
			return err
		}
		data, err := internal.ParseTakeoutZip(zipPath)
		if err != nil {
			return err
		}
		ptGames, achGames, backfilled, err := internal.BuildAndroidTakeoutOutputs(
			data, overrides, playtimeOut, achOut, backfill, minHours,
		)
		if err != nil {
			return err
		}
		fmt.Printf("Imported Android Takeout: %d games in %s, %d games in %s", ptGames, playtimeOut, achGames, achOut)
		if backfill {
			fmt.Printf(", %d backfilled posts", backfilled)
		}
		fmt.Println()
		return nil
	},
}

func init() {
	rootCmd.AddCommand(takeoutCmd)
	takeoutCmd.Flags().String("zip", "", "Path to a specific Google Takeout zip archive")
	takeoutCmd.Flags().StringP("dir", "d", "", "Directory containing Google Takeout zip archives (picks newest Play Games export)")
	takeoutCmd.Flags().String("overrides", "android-overrides.yaml", "Optional YAML file mapping Android package names to IGDB titles, igdb:<id>, or ignore")
	takeoutCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID (falls back to IGDB_CLIENT_ID)")
	takeoutCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
	takeoutCmd.Flags().String("playtime-output", "data/android-playtime.json", "Path to write Android playtime JSON")
	takeoutCmd.Flags().String("achievements-output", "data/android-achievements.json", "Path to write Android achievements JSON")
	takeoutCmd.Flags().Bool("backfill", false, "Create backfill posts for Android games not yet in content/posts/")
	takeoutCmd.Flags().Float64("min-hours", 0.5, "Minimum Android playtime hours when --backfill is enabled")
}
