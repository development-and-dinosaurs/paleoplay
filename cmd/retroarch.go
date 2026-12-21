package cmd

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var retroarchCmd = &cobra.Command{
	Use:   "retroarch",
	Short: "Credit RetroArch playtime and RetroAchievements to the games played, not RetroArch.",
	Long: `Credit RetroArch playtime and RetroAchievements to the games played, not RetroArch.

Reads RetroArch's runtime logs (.lrtl files from playlists/logs, enable
"Save Runtime Log" in RetroArch's Playlists settings) from --logs-dir, and/or
fetches unlocks and playtime from RetroAchievements for --ra-user. Each game
is matched to data/games/*.json by RetroAchievements ID, IGDB ID or title,
and a game file is created when there is no match.

Playtime comes from the runtime logs when a game has one, and from
RetroAchievements otherwise. Lifetime minutes and daily deltas are written to
data/retroarch-playtime.json; unlocks go to data/retroachievements.json and
the game files. The RetroArch Steam app's game file is hidden, so its time
isn't counted twice.

Either source can be left out. A run without one keeps that source's previous
minutes, so a CI job can sync RetroAchievements while logs are imported
elsewhere.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		logsDir := cmd.Flag("logs-dir").Value.String()
		raUser := cmd.Flag("ra-user").Value.String()
		if raUser == "" {
			raUser = os.Getenv("RETROACHIEVEMENTS_USER")
		}
		raKey := cmd.Flag("ra-api-key").Value.String()
		if raKey == "" {
			raKey = os.Getenv("RETROACHIEVEMENTS_API_KEY")
		}
		if raUser != "" && raKey == "" {
			return errors.New("--ra-user needs --ra-api-key (or export RETROACHIEVEMENTS_API_KEY)")
		}
		if logsDir == "" && raUser == "" {
			return errors.New("specify --logs-dir, --ra-user, or both")
		}
		refresh, _ := cmd.Flags().GetBool("refresh")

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

		overrides, err := internal.LoadAndroidOverrides(cmd.Flag("overrides").Value.String())
		if err != nil {
			return err
		}
		in := internal.RetroArchSyncInput{
			Overrides:    overrides,
			PlaytimePath: cmd.Flag("playtime-output").Value.String(),
			GamesDir:     internal.GamesDir,
			Now:          now,
		}
		in.CountFirstRun, _ = cmd.Flags().GetBool("count-first-run")

		if raUser != "" {
			raPath := cmd.Flag("achievements-output").Value.String()
			store, err := internal.LoadRAStore(raPath)
			if err != nil {
				return err
			}
			client := internal.RAClient{User: raUser, APIKey: raKey}
			fetched, skipped, failed, err := internal.SyncRetroAchievements(client, store, refresh)
			if err != nil {
				return err
			}
			if err := internal.WriteRAStore(raPath, store); err != nil {
				return err
			}
			fmt.Printf("Synced RetroAchievements to %s: %d fetched, %d unchanged, %d failed\n", raPath, fetched, skipped, failed)
			in.RAGames = store
		}

		if logsDir != "" {
			runtimes, err := internal.ScanRetroArchLogs(logsDir)
			if err != nil {
				return err
			}
			if runtimes == nil {
				runtimes = []internal.RetroArchRuntime{}
			}
			fmt.Printf("Read RetroArch runtime logs for %d games from %s\n", len(runtimes), logsDir)
			in.Runtimes = runtimes
		}

		res, err := internal.SyncRetroArchIntoGames(in)
		if err != nil {
			return err
		}
		fmt.Printf("Updated %d game files (%d created, %d ignored)", res.Games, res.Created, res.Ignored)
		if res.DeltaGames > 0 {
			fmt.Printf(", +%d min across %d games", res.DeltaMinutes, res.DeltaGames)
		}
		fmt.Println()
		return nil
	},
}

func init() {
	rootCmd.AddCommand(retroarchCmd)
	retroarchCmd.Flags().StringP("logs-dir", "d", "", "Directory holding RetroArch runtime logs (playlists/logs, or several devices' copies)")
	retroarchCmd.Flags().String("ra-user", "", "RetroAchievements username (falls back to RETROACHIEVEMENTS_USER)")
	retroarchCmd.Flags().String("ra-api-key", "", "RetroAchievements web API key (falls back to RETROACHIEVEMENTS_API_KEY)")
	retroarchCmd.Flags().Bool("refresh", false, "Re-fetch every RetroAchievements game, not just changed ones")
	retroarchCmd.Flags().String("overrides", "retroarch-overrides.yaml", "Optional YAML file mapping log names, RetroAchievements titles or ra:<game id> to a title, igdb:<id>, or ignore")
	retroarchCmd.Flags().String("playtime-output", "data/retroarch-playtime.json", "Path to read/write RetroArch playtime JSON")
	retroarchCmd.Flags().String("achievements-output", "data/retroachievements.json", "Path to read/write RetroAchievements JSON")
	retroarchCmd.Flags().Bool("count-first-run", false, "On the first run, count play from the last day as that day's playtime (when RetroArch play only just started)")
	retroarchCmd.Flags().String("date", "", "Override UTC date (YYYY-MM-DD) for daily playtime deltas")
	retroarchCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID for matching and metadata (falls back to IGDB_CLIENT_ID)")
	retroarchCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret for matching and metadata (falls back to IGDB_CLIENT_SECRET)")
}
