package cmd

import (
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/development-and-dinosaurs/paleoplay/internal"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var augmentCmd = &cobra.Command{
	Use:   "augment",
	Short: "Augment existing blog posts with additional details.",
	Long: `Augment existing blog posts with additional details.
	
This will work through the list of blog posts and add any additional 
details that are missing, such as those added in later versions of
Paleoplay.`,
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

		posts, err := os.ReadDir("content/posts")
		if err != nil {
			log.Fatalf("could not get posts: %v", err)
		}
		if steamApiKey != "" {
			internal.InitSteamApi(steamApiKey)
		}
		if igdbClientID != "" && igdbClientSecret != "" {
			internal.InitIGDB(igdbClientID, igdbClientSecret)
		}
		internal.InitSteam([]string{})
		for _, post := range posts {
			p := internal.PostData{}
			contents, err := os.ReadFile("content/posts/" + post.Name())
			if err != nil {
				fmt.Println(err)
				continue
			}
			yaml.Unmarshal(contents, &p)
			if p.Paleoplay >= internal.PaleoplayVersion {
				continue
			}
			if p.SteamId == "" && (p.IgdbId != "" || strings.EqualFold(p.Platform, "Android")) {
				if p.IgdbId != "" && internal.IGDBConfigured() {
					fmt.Println("Augmenting post " + p.FileName())
					internal.AugmentPost(p)
				}
				continue
			}
			if p.SteamId == "" {
				p.SteamId = internal.GetSteamId(p.Game)
			}
			if p.SteamId != "" {
				fmt.Println("Augmenting post " + p.FileName())
				internal.AugmentPost(p)
			}
		}
	},
}

func init() {
	rootCmd.AddCommand(augmentCmd)
	augmentCmd.Flags().StringP("steam-api-key", "s", "", "Optional Steam Web API key (falls back to STEAM_API_KEY)")
	augmentCmd.Flags().String("igdb-client-id", "", "Optional Twitch/IGDB Client ID (falls back to IGDB_CLIENT_ID)")
	augmentCmd.Flags().String("igdb-client-secret", "", "Optional Twitch/IGDB Client Secret (falls back to IGDB_CLIENT_SECRET)")
}
