package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var androidUsageCmd = &cobra.Command{
	Use:   "android-usage",
	Short: "Import daily Android playtime JSON files exported by Paleoplay Android.",
	Long: `Import daily usage-YYYY-MM-DD.json files exported by the Paleoplay Android
companion app, merge them idempotently into data/android-playtime.json, and
update matching data/games/*.json records.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dir := cmd.Flag("dir").Value.String()
		if dir == "" {
			return errors.New("specify --dir containing usage-YYYY-MM-DD.json files")
		}
		overridesPath := cmd.Flag("overrides").Value.String()
		playtimeOut := cmd.Flag("playtime-output").Value.String()
		gamesDir := cmd.Flag("games-dir").Value.String()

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

		overrides, err := internal.LoadAndroidOverrides(overridesPath)
		if err != nil {
			return err
		}
		days, games, err := internal.MergeAndroidUsageDir(dir, overrides, playtimeOut, gamesDir)
		if err != nil {
			return err
		}
		fmt.Printf("Imported Android daily usage: %d day file(s), %d game(s) updated in %s\n", days, games, playtimeOut)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(androidUsageCmd)
	androidUsageCmd.Flags().StringP("dir", "d", "", "Directory containing usage-YYYY-MM-DD.json files")
	androidUsageCmd.Flags().String("overrides", "android-overrides.yaml", "Optional YAML file mapping Android package names to IGDB titles, igdb:<id>, or ignore")
	androidUsageCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID (falls back to IGDB_CLIENT_ID)")
	androidUsageCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
	androidUsageCmd.Flags().String("playtime-output", "data/android-playtime.json", "Path to read/write Android playtime JSON")
	androidUsageCmd.Flags().String("games-dir", "data/games", "Directory containing per-game JSON files")
}
