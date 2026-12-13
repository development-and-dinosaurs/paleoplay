package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var playtimeCmd = &cobra.Command{
	Use:   "playtime",
	Short: "Sync Steam playtime hours into data/playtime.json.",
	Long: `Sync Steam playtime hours into data/playtime.json.

Fetches all played games from Steam's GetOwnedGames API for the specified user
and writes a deterministic JSON map keyed by Steam App ID.`,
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

		internal.InitSteamApi(steamApiKey)
		games, _, err := internal.GetOwnedGames(user)
		if err != nil {
			return err
		}
		written, err := internal.WritePlaytime(output, games)
		if err != nil {
			return err
		}
		fmt.Printf("Synced playtime for %d played games (out of %d owned) to %s\n", written, len(games), output)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(playtimeCmd)
	playtimeCmd.Flags().StringP("user", "u", "", "The Steam user or 64-bit Steam ID to sync playtime for (required)")
	playtimeCmd.MarkFlagRequired("user")
	playtimeCmd.Flags().StringP("steam-api-key", "s", "", "Steam Web API key (falls back to STEAM_API_KEY)")
	playtimeCmd.Flags().StringP("output", "o", "data/playtime.json", "Path to write playtime JSON")
}
