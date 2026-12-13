package cmd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var playtimeCmd = &cobra.Command{
	Use:   "playtime",
	Short: "Sync Steam playtime hours into data/playtime.json and daily deltas into data/playtime-YYYY.json.",
	Long: `Sync Steam playtime hours into data/playtime.json and daily deltas into data/playtime-YYYY.json.

Fetches all played games from Steam's GetOwnedGames API for the specified user,
diffs against the previous snapshot to record daily playtime deltas (including
Steam Deck minutes), and updates the lifetime snapshot.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		user := cmd.Flag("user").Value.String()
		steamApiKey := cmd.Flag("steam-api-key").Value.String()
		if steamApiKey == "" {
			steamApiKey = os.Getenv("STEAM_API_KEY")
		}
		if steamApiKey == "" {
			return errors.New("required flag \"steam-api-key\" not set (or export STEAM_API_KEY)")
		}
		output := cmd.Flag("output").Value.String()
		syncGames, _ := cmd.Flags().GetBool("sync-games")
		maxNewGames, _ := cmd.Flags().GetInt("max-new-games")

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

		now := time.Now().UTC()
		if dateFlag := cmd.Flag("date").Value.String(); dateFlag != "" {
			parsed, err := time.Parse("2006-01-02", dateFlag)
			if err != nil {
				return fmt.Errorf("invalid --date %q (expected YYYY-MM-DD): %w", dateFlag, err)
			}
			now = parsed
		}

		internal.InitSteamApi(steamApiKey)
		games, _, err := internal.GetOwnedGames(user)
		if err != nil {
			return err
		}
		written, deltaGames, deltaMinutes, err := internal.SyncPlaytime(output, games, now)
		if err != nil {
			return err
		}
		var createdGames, linkedGames int
		if syncGames {
			var syncErr error
			createdGames, linkedGames, _, syncErr = internal.SyncSteamLibraryToGames(internal.GamesDir, games, maxNewGames)
			if syncErr != nil {
				return syncErr
			}
		}
		mergedGames, err := internal.MergeSteamPlaytimeIntoGames(internal.GamesDir, games)
		if err != nil {
			return err
		}
		fmt.Printf("Synced playtime for %d played games (out of %d owned) to %s (updated %d game files", written, len(games), output, mergedGames)
		if syncGames && (createdGames > 0 || linkedGames > 0) {
			fmt.Printf(", created %d, linked %d", createdGames, linkedGames)
		}
		fmt.Print(")")
		if deltaGames > 0 {
			fmt.Printf(" (+%d min across %d games on %s)", deltaMinutes, deltaGames, now.Format("2006-01-02"))
		}
		fmt.Println()
		return nil
	},
}

func init() {
	rootCmd.AddCommand(playtimeCmd)
	playtimeCmd.Flags().StringP("user", "u", "", "The Steam user or 64-bit Steam ID to sync playtime for (required)")
	playtimeCmd.MarkFlagRequired("user")
	playtimeCmd.Flags().StringP("steam-api-key", "s", "", "Steam Web API key (falls back to STEAM_API_KEY)")
	playtimeCmd.Flags().StringP("output", "o", "data/playtime.json", "Path to write playtime snapshot JSON")
	playtimeCmd.Flags().String("date", "", "Override UTC date (YYYY-MM-DD) for daily playtime deltas")
	playtimeCmd.Flags().Bool("sync-games", false, "Create/link data/games/*.json entries for played Steam games missing from the library")
	playtimeCmd.Flags().Int("max-new-games", 25, "Maximum number of new data/games/*.json entries to create per run when --sync-games is set (0 = unlimited)")
	playtimeCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID for metadata enrichment when --sync-games is set (falls back to IGDB_CLIENT_ID)")
	playtimeCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret for metadata enrichment when --sync-games is set (falls back to IGDB_CLIENT_SECRET)")
}
