package cmd

import (
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var augmentCmd = &cobra.Command{
	Use:   "augment",
	Short: "Augment existing game records in data/games/ with updated metadata and covers.",
	Long: `Augment existing game records in data/games/ with updated metadata and covers.

Refreshes IGDB/Steam metadata, release years, and locally cached cover art for
each game whose paleoplay version is older than the current format (or pass
--force to refresh every game).`,
	Run: func(cmd *cobra.Command, args []string) {
		steamApiKey := cmd.Flag("steam-api-key").Value.String()
		if steamApiKey == "" {
			steamApiKey = os.Getenv("STEAM_API_KEY")
		}
		igdbClientID := cmd.Flag("igdb-client-id").Value.String()
		if igdbClientID == "" {
			igdbClientID = os.Getenv("IGDB_CLIENT_ID")
		}
		igdbClientSecret := cmd.Flag("igdb-client-secret").Value.String()
		if igdbClientSecret == "" {
			igdbClientSecret = os.Getenv("IGDB_CLIENT_SECRET")
		}
		force, _ := cmd.Flags().GetBool("force")

		games, err := internal.LoadAllGames(internal.GamesDir)
		if err != nil {
			log.Fatalf("could not load games: %v", err)
		}
		if steamApiKey != "" {
			internal.InitSteamApi(steamApiKey)
		}
		if igdbClientID != "" && igdbClientSecret != "" {
			internal.InitIGDB(igdbClientID, igdbClientSecret)
		}
		internal.InitSteam([]string{})

		for _, g := range games {
			if !force && g.Paleoplay >= internal.PaleoplayVersion && g.Cover != "" {
				continue
			}
			if g.IDs.Steam == "" && g.IDs.IGDB == "" {
				fmt.Printf("Skipping %s: no steam or igdb ID\n", g.Slug)
				continue
			}
			fmt.Printf("Augmenting %s\n", g.Slug)
			if err := internal.AugmentGame(g); err != nil {
				if errors.Is(err, internal.ErrIGDBUnavailable) {
					log.Fatalf("stopping augment at %s: %v", g.Slug, err)
				}
				fmt.Printf("  Error augmenting %s: %v\n", g.Slug, err)
			}
		}
	},
}

func init() {
	rootCmd.AddCommand(augmentCmd)
	augmentCmd.Flags().StringP("steam-api-key", "s", "", "Optional Steam Web API key (falls back to STEAM_API_KEY)")
	augmentCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID (falls back to IGDB_CLIENT_ID)")
	augmentCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
	augmentCmd.Flags().Bool("force", false, "Refresh metadata and covers for all games even if already at the latest version")
}
