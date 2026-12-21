package cmd

import (
	"fmt"
	"sort"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
)

var normalizeCmd = &cobra.Command{
	Use:   "normalize",
	Short: "Rewrite data/games/*.json in Paleoplay's canonical form.",
	Long: `Rewrite data/games/*.json in Paleoplay's canonical form.

Game files written by hand or by other tools can have their keys in another
order, \u escapes instead of plain UTF-8, or empty lists. They are rewritten
the way Paleoplay writes them, so later syncs only show real changes in their
diffs. Run it once and commit the result on its own.

A file is only rewritten when nothing but empty values would change; files
with unknown fields or anything else that wouldn't survive are listed and
left alone.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		res, err := internal.NormalizeGameFiles(internal.GamesDir, dryRun)
		if err != nil {
			return err
		}
		verb := "Rewrote"
		if dryRun {
			verb = "Would rewrite"
		}
		fmt.Printf("%s %d game files (%d already canonical, %d skipped)\n",
			verb, len(res.Rewritten), res.Unchanged, len(res.Skipped))
		skipped := make([]string, 0, len(res.Skipped))
		for path := range res.Skipped {
			skipped = append(skipped, path)
		}
		sort.Strings(skipped)
		for _, path := range skipped {
			fmt.Printf("  Skipped %s: %s\n", path, res.Skipped[path])
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(normalizeCmd)
	normalizeCmd.Flags().Bool("dry-run", false, "Report what would change without writing")
}
