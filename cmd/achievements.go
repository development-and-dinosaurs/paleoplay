package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var achievementsCmd = &cobra.Command{
	Use:   "achievements",
	Short: "Sync Steam achievements and global rarity into data/achievements.json.",
	Long: `Sync Steam achievements and global rarity into data/achievements.json.

Fetches unlocked achievements (with exact unlock timestamps going back to 2009)
and global rarity percentages for all played Steam games. Subsequent runs only
re-fetch games whose playtime has changed unless --refresh is passed.`,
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
		refresh, _ := cmd.Flags().GetBool("refresh")

		internal.InitSteamApi(steamApiKey)
		games, steamID64, err := internal.GetOwnedGames(user)
		if err != nil {
			return err
		}
		fetched, skipped, failed, err := internal.SyncAchievements(output, steamID64, games, refresh)
		if err != nil {
			return err
		}
		fmt.Printf("Synced achievements to %s: %d fetched, %d unchanged/skipped, %d failed\n", output, fetched, skipped, failed)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(achievementsCmd)
	achievementsCmd.Flags().StringP("user", "u", "", "The Steam user or 64-bit Steam ID to sync achievements for (required)")
	achievementsCmd.MarkFlagRequired("user")
	achievementsCmd.Flags().StringP("steam-api-key", "s", "", "Steam Web API key (falls back to STEAM_API_KEY)")
	achievementsCmd.Flags().StringP("output", "o", "data/achievements.json", "Path to write achievements JSON")
	achievementsCmd.Flags().Bool("refresh", false, "Re-fetch achievements for all played games even if playtime has not changed")
}
