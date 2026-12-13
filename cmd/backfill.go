package cmd

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var backfillCmd = &cobra.Command{
	Use:   "backfill",
	Short: "Backfill older Steam games into content/posts/ without requiring screenshots.",
	Long: `Backfill older Steam games into content/posts/ without requiring screenshots.

Creates standard posts with images: [] and backfill: true, enriched with IGDB
and Steam metadata plus locally cached cover art. Play dates are automatically
recovered in order from: CSV override -> Steam last played -> latest unlocked
Steam achievement -> --fallback-date. Games already present in content/posts/
are automatically skipped.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		user := cmd.Flag("user").Value.String()
		steamApiKey := cmd.Flag("steam-api-key").Value.String()
		if steamApiKey == "" {
			steamApiKey = os.Getenv("STEAM_API_KEY")
		}
		if steamApiKey == "" {
			return errors.New("required flag \"steam-api-key\" not set (or export STEAM_API_KEY)")
		}
		igdbClientID := cmd.Flag("igdb-client-id").Value.String()
		if igdbClientID == "" {
			igdbClientID = os.Getenv("IGDB_CLIENT_ID")
		}
		igdbClientSecret := cmd.Flag("igdb-client-secret").Value.String()
		if igdbClientSecret == "" {
			igdbClientSecret = os.Getenv("IGDB_CLIENT_SECRET")
		}
		steamIDsFlag := cmd.Flag("steam-ids").Value.String()
		filePath := cmd.Flag("file").Value.String()
		fallbackDate := cmd.Flag("fallback-date").Value.String()
		minHours, _ := cmd.Flags().GetFloat64("min-hours")
		dryRun, _ := cmd.Flags().GetBool("dry-run")

		internal.InitSteamApi(steamApiKey)
		internal.InitSteam([]string{})
		if igdbClientID != "" && igdbClientSecret != "" {
			internal.InitIGDB(igdbClientID, igdbClientSecret)
		}

		existing, err := internal.ExistingSteamIDs("content/posts")
		if err != nil {
			return err
		}
		fmt.Printf("Found %d existing Steam games in content/posts/\n", len(existing))

		var ownedByID map[string]internal.OwnedGame
		var steamID64 string
		if user != "" {
			owned, sid, err := internal.GetOwnedGames(user)
			if err != nil {
				return err
			}
			steamID64 = sid
			ownedByID = make(map[string]internal.OwnedGame, len(owned))
			for _, g := range owned {
				ownedByID[strconv.Itoa(g.AppID)] = g
			}
			fmt.Printf("Fetched %d owned Steam games for %s\n", len(owned), user)
		}

		var targets []internal.BackfillTarget
		switch {
		case filePath != "":
			targets, err = internal.ParseBackfillCSV(filePath)
			if err != nil {
				return err
			}
			for i := range targets {
				if g, ok := ownedByID[targets[i].SteamID]; ok {
					targets[i].Name = g.Name
					targets[i].Minutes = g.PlaytimeForever
					targets[i].LastPlayed = g.LastPlayed
				}
			}
		case steamIDsFlag != "":
			for _, part := range strings.Split(steamIDsFlag, ",") {
				id := strings.TrimSpace(part)
				if id == "" {
					continue
				}
				t := internal.BackfillTarget{SteamID: id}
				if g, ok := ownedByID[id]; ok {
					t.Name = g.Name
					t.Minutes = g.PlaytimeForever
					t.LastPlayed = g.LastPlayed
				}
				targets = append(targets, t)
			}
		default:
			if user == "" {
				return errors.New("specify --user (with --min-hours), --steam-ids, or --file")
			}
			minMinutes := int(math.Round(minHours * 60))
			for _, g := range ownedByID {
				if g.PlaytimeForever <= 0 || g.PlaytimeForever < minMinutes {
					continue
				}
				targets = append(targets, internal.BackfillTarget{
					SteamID:    strconv.Itoa(g.AppID),
					Name:       g.Name,
					Minutes:    g.PlaytimeForever,
					LastPlayed: g.LastPlayed,
				})
			}
			sort.Slice(targets, func(i, j int) bool {
				if targets[i].Minutes != targets[j].Minutes {
					return targets[i].Minutes > targets[j].Minutes
				}
				return targets[i].SteamID < targets[j].SteamID
			})
		}

		// Filter out games already in the gamelog.
		var missing []internal.BackfillTarget
		for _, t := range targets {
			if existing[t.SteamID] {
				continue
			}
			missing = append(missing, t)
		}
		fmt.Printf("Processing %d missing Steam games (dry-run=%v)\n", len(missing), dryRun)

		created, skippedNoDate, failed := 0, 0, 0
		for i, t := range missing {
			label := t.SteamID
			if t.Name != "" {
				label = fmt.Sprintf("%s (%s)", t.Name, t.SteamID)
			}
			date, source := internal.ResolveBackfillDate(t.Date, t.LastPlayed, steamID64, t.SteamID, fallbackDate)
			if date == "" {
				fmt.Printf("[%d/%d] Skipping %s (%.1fh): no last_played or achievement date (pass --fallback-date or add to CSV)\n",
					i+1, len(missing), label, float64(t.Minutes)/60.0)
				skippedNoDate++
				continue
			}

			if dryRun {
				fmt.Printf("[%d/%d] [dry-run] Would backfill %s (%.1fh) -> %s [%s]\n",
					i+1, len(missing), label, float64(t.Minutes)/60.0, date, source)
				created++
				continue
			}

			fmt.Printf("[%d/%d] Backfilling %s -> %s [%s]\n", i+1, len(missing), label, date, source)
			postData, err := internal.BuildPost(internal.ImageGrouping{
				SteamId: t.SteamID,
				Game:    t.Name,
				Date:    date,
			})
			if err != nil {
				fmt.Printf("  Skipping %s: %v\n", label, err)
				failed++
				continue
			}
			postData.Backfill = true
			if cover, err := internal.EnsureCover(postData.Game, postData.SteamId, postData.CoverImageID); err == nil {
				postData.Cover = cover
			}
			if err := internal.WritePost(postData); err != nil {
				fmt.Printf("  Failed to write %s: %v\n", label, err)
				failed++
				continue
			}
			created++
		}

		fmt.Printf("Backfill complete: %d created, %d skipped (no date), %d failed\n", created, skippedNoDate, failed)
		if failed > 0 {
			return fmt.Errorf("%d of %d backfilled posts failed", failed, len(missing))
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(backfillCmd)
	backfillCmd.Flags().StringP("user", "u", "", "Steam user or 64-bit Steam ID (for library, last_played, and achievement date lookup)")
	backfillCmd.Flags().StringP("steam-api-key", "s", "", "Steam Web API key (falls back to STEAM_API_KEY)")
	backfillCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID (falls back to IGDB_CLIENT_ID)")
	backfillCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
	backfillCmd.Flags().String("steam-ids", "", "Comma-separated list of Steam App IDs to backfill")
	backfillCmd.Flags().StringP("file", "f", "", "Optional CSV file of steamId[,date] rows to backfill")
	backfillCmd.Flags().Float64("min-hours", 0, "Minimum Steam playtime hours when backfilling from --user without --steam-ids/--file")
	backfillCmd.Flags().String("fallback-date", "", "Fallback YYYY-MM-DD date when Steam has no last_played or achievement timestamp")
	backfillCmd.Flags().Bool("dry-run", false, "Print which games and dates would be backfilled without writing any files")
}
