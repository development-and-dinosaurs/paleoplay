package internal

import (
	"slices"
	"strings"
)

// raConsolePlatforms maps RetroAchievements console names to the platform
// names game files use. Consoles not listed keep RetroAchievements' name.
var raConsolePlatforms = map[string]string{
	"NES/Famicom":             "NES",
	"SNES/Super Famicom":      "SNES",
	"Genesis/Mega Drive":      "Sega Mega Drive",
	"Master System":           "Sega Master System",
	"Game Gear":               "Sega Game Gear",
	"Sega CD":                 "Sega Mega-CD",
	"32X":                     "Sega 32X",
	"Saturn":                  "Sega Saturn",
	"Dreamcast":               "Sega Dreamcast",
	"PlayStation":             "PS1",
	"PlayStation 2":           "PS2",
	"PlayStation Portable":    "PSP",
	"PC Engine/TurboGrafx-16": "PC Engine",
}

// retroCorePlatforms maps lower-case RetroArch core name prefixes to the
// consoles the core emulates. Cores that cover several consoles list them
// all; the game file's existing platforms then pick one.
var retroCorePlatforms = []struct {
	prefix    string
	platforms []string
}{
	{"gambatte", []string{"Game Boy", "Game Boy Color"}},
	{"tgb dual", []string{"Game Boy", "Game Boy Color"}},
	{"sameboy", []string{"Game Boy", "Game Boy Color"}},
	{"gearboy", []string{"Game Boy", "Game Boy Color"}},
	{"mgba", []string{"Game Boy", "Game Boy Color", "Game Boy Advance"}},
	{"vba", []string{"Game Boy Advance"}},
	{"gpsp", []string{"Game Boy Advance"}},
	{"beetle gba", []string{"Game Boy Advance"}},
	{"snes9x", []string{"SNES"}},
	{"bsnes", []string{"SNES"}},
	{"mesen-s", []string{"SNES"}},
	{"mesen", []string{"NES"}},
	{"nestopia", []string{"NES"}},
	{"fceumm", []string{"NES"}},
	{"quicknes", []string{"NES"}},
	{"genesis plus gx", []string{"Sega Mega Drive", "Sega Master System", "Sega Game Gear", "Sega Mega-CD"}},
	{"picodrive", []string{"Sega Mega Drive", "Sega Master System", "Sega Mega-CD", "Sega 32X"}},
	{"blastem", []string{"Sega Mega Drive"}},
	{"beetle psx", []string{"PS1"}},
	{"swanstation", []string{"PS1"}},
	{"duckstation", []string{"PS1"}},
	{"pcsx rearmed", []string{"PS1"}},
	{"pcsx2", []string{"PS2"}},
	{"lrps2", []string{"PS2"}},
	{"ppsspp", []string{"PSP"}},
	{"mupen64plus", []string{"Nintendo 64"}},
	{"parallel n64", []string{"Nintendo 64"}},
	{"melonds", []string{"Nintendo DS"}},
	{"desmume", []string{"Nintendo DS"}},
	{"dolphin", []string{"GameCube", "Wii"}},
	{"beetle saturn", []string{"Sega Saturn"}},
	{"yabause", []string{"Sega Saturn"}},
	{"kronos", []string{"Sega Saturn"}},
	{"flycast", []string{"Sega Dreamcast"}},
	{"beetle pce", []string{"PC Engine"}},
}

// isRetroConsolePlatform reports whether p is a console RetroArch play can
// be credited to.
func isRetroConsolePlatform(p string) bool {
	if p == "Game Boy" || p == "Game Boy Color" || p == "Game Boy Advance" ||
		p == "Nintendo 64" || p == "Nintendo DS" || p == "GameCube" || p == "Wii" {
		return true
	}
	for _, v := range raConsolePlatforms {
		if v == p {
			return true
		}
	}
	return false
}

// raConsolePlatform returns the game-file platform for a RetroAchievements
// console name.
func raConsolePlatform(console string) string {
	if p, ok := raConsolePlatforms[console]; ok {
		return p
	}
	return console
}

// corePlatforms returns the consoles a RetroArch core emulates, or nil when
// the core is unknown.
func corePlatforms(core string) []string {
	c := strings.ToLower(strings.TrimSpace(core))
	for _, e := range retroCorePlatforms {
		if strings.HasPrefix(c, e.prefix) {
			return e.platforms
		}
	}
	return nil
}

// retroPlatform picks the console to credit RetroArch play to, from (in
// order) RetroAchievements' console for the game, the cores that ran it
// (narrowed by the game file's platforms when a core covers several
// consoles), the platform chosen on an earlier run, and the game file's one
// retro console. It falls back to RetroArchPlatform.
func retroPlatform(raConsole string, cores []string, prev string, existing []string) string {
	if raConsole != "" {
		return raConsolePlatform(raConsole)
	}
	var candidates []string
	for _, core := range cores {
		candidates = mergeSorted(candidates, corePlatforms(core))
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	if len(candidates) > 1 {
		var known []string
		for _, c := range candidates {
			if slices.Contains(existing, c) {
				known = append(known, c)
			}
		}
		if len(known) == 1 {
			return known[0]
		}
	}
	if prev != "" && prev != RetroArchPlatform {
		return prev
	}
	var retro []string
	for _, p := range existing {
		if isRetroConsolePlatform(p) {
			retro = append(retro, p)
		}
	}
	if len(retro) == 1 {
		return retro[0]
	}
	return RetroArchPlatform
}

// isRASubset reports whether a RetroAchievements title is a subset (bonus
// or challenge set) rather than a game's base set. RetroAchievements titles
// subsets "<Game> [Subset - <Name>]".
func isRASubset(title string) bool {
	return strings.Contains(strings.ToLower(title), "[subset")
}
