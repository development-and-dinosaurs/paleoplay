package internal

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndroidFilename(t *testing.T) {
	tests := []struct {
		name      string
		filename  string
		parentDir string
		wantDate  string
		wantRaw   string
		wantDot   string
		wantOK    bool
	}{
		{
			name:     "underscore package with short activity",
			filename: "Screenshot_20261212_112751_com_blizzard_diablo_immortal_UnityPlayerActivity.png",
			wantDate: "2026-12-12",
			wantRaw:  "com_blizzard_diablo_immortal",
			wantDot:  "com.blizzard.diablo.immortal",
			wantOK:   true,
		},
		{
			name:     "underscore package with fully qualified activity",
			filename: "Screenshot_20261212_112751_com_tencent_mhadv_com_unity3d_player_UnityPlayerActivity.jpg",
			wantDate: "2026-12-12",
			wantRaw:  "com_tencent_mhadv",
			wantDot:  "com.tencent.mhadv",
			wantOK:   true,
		},
		{
			name:     "underscore package without activity",
			filename: "Screenshot_20261212_112751_com_tencent_mhadv.png",
			wantDate: "2026-12-12",
			wantRaw:  "com_tencent_mhadv",
			wantDot:  "com.tencent.mhadv",
			wantOK:   true,
		},
		{
			name:     "dashed timestamp with dotted package and activity",
			filename: "Screenshot_2026-12-12-11-27-51-123_com.playstack.balatro.android_UnityPlayerActivity.webp",
			wantDate: "2026-12-12",
			wantRaw:  "com.playstack.balatro.android",
			wantDot:  "com.playstack.balatro.android",
			wantOK:   true,
		},
		{
			name:     "plain app name suffix",
			filename: "Screenshot_20261212_112751_Balatro.png",
			wantDate: "2026-12-12",
			wantRaw:  "Balatro",
			wantDot:  "",
			wantOK:   true,
		},
		{
			name:      "timestamp only with subfolder fallback",
			filename:  "Screenshot_20261212-112751.png",
			parentDir: "Slay the Spire",
			wantDate:  "2026-12-12",
			wantRaw:   "Slay the Spire",
			wantDot:   "",
			wantOK:    true,
		},
		{
			name:     "timestamp only without subfolder fails",
			filename: "Screenshot_20261212-112751.png",
			wantOK:   false,
		},
		{
			name:     "square enix android_googleplay package with uppercase suffix and activity",
			filename: "Screenshot_20261212_112751_com_square_enix_android_googleplay_DD_UnityPlayerActivity.png",
			wantDate: "2026-12-12",
			wantRaw:  "com_square_enix_android_googleplay_DD",
			wantDot:  "com.square.enix.android.googleplay.DD",
			wantOK:   true,
		},
		{
			name:     "non-image ignored",
			filename: "Screenshot_20261212_112751_com_tencent_mhadv_MainActivity.txt",
			wantOK:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			date, rawPkg, dottedPkg, ok := ParseAndroidFilename(tc.filename, tc.parentDir)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if gotDate := date.Format("2006-01-02"); gotDate != tc.wantDate {
				t.Errorf("date = %q, want %q", gotDate, tc.wantDate)
			}
			if rawPkg != tc.wantRaw {
				t.Errorf("rawPkg = %q, want %q", rawPkg, tc.wantRaw)
			}
			if dottedPkg != tc.wantDot {
				t.Errorf("dottedPkg = %q, want %q", dottedPkg, tc.wantDot)
			}
		})
	}
}

func TestResolvePlayStoreTitle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("id") {
		case "com.blizzard.diablo.immortal":
			w.Write([]byte(`<html><head><title>Diablo Immortal - Apps on Google Play</title></head></html>`))
		case "com.example.my_game":
			w.Write([]byte(`<html><head><meta property="og:title" content="Tom &amp; Jerry: Chase - Apps on Google Play"></head></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	origURL := playStoreBaseURL
	playStoreBaseURL = srv.URL
	playStoreCache = make(map[string]string)
	t.Cleanup(func() {
		playStoreBaseURL = origURL
		playStoreCache = make(map[string]string)
	})

	title, err := ResolvePlayStoreTitle("com.blizzard.diablo.immortal")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if title != "Diablo Immortal" {
		t.Fatalf("title = %q, want %q", title, "Diablo Immortal")
	}

	// Falls back to joining final two segments with underscore when all-dots 404s.
	title, err = ResolvePlayStoreTitle("com.example.my.game")
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if title != "Tom & Jerry: Chase" {
		t.Fatalf("title = %q, want %q", title, "Tom & Jerry: Chase")
	}

	_, err = ResolvePlayStoreTitle("com.does.not.exist")
	if !errors.Is(err, ErrPlayStoreNotFound) {
		t.Fatalf("err = %v, want ErrPlayStoreNotFound", err)
	}
}

func TestScanAndGroupAndroidDir(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"Screenshot_20261210_100000_com_blizzard_diablo_immortal_MainActivity.png",
		"Screenshot_20261210_100500_com_blizzard_diablo_immortal_MainActivity.png",
		"Screenshot_20261211_120000_com_tencent_mhadv_GameActivity.jpg",
		"Screenshot_20261211_130000_com_android_systemui_StatusBar.png",
		"Screenshot_20261211_140000_com_already_done_MainActivity.png",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("img"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	overridesFile := filepath.Join(dir, "overrides.yaml")
	err := os.WriteFile(overridesFile, []byte(`
"com_tencent_mhadv": "Monster Hunter Outlanders"
"com.android.systemui": "ignore"
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	overrides, err := LoadAndroidOverrides(overridesFile)
	if err != nil {
		t.Fatal(err)
	}

	state := []string{"android:Screenshot_20261211_140000_com_already_done_MainActivity.png"}
	screenshots, ignored, err := ScanAndroidDir(dir, state, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if len(ignored) != 1 || ignored[0] != "android:Screenshot_20261211_130000_com_android_systemui_StatusBar.png" {
		t.Fatalf("ignored = %v", ignored)
	}
	if len(screenshots) != 3 {
		t.Fatalf("got %d screenshots, want 3", len(screenshots))
	}

	groups := GroupAndroidScreenshots(screenshots)
	if len(groups) != 2 {
		t.Fatalf("got %d groups, want 2", len(groups))
	}
	if groups[0].Date != "2026-12-10" || groups[0].Game != "com.blizzard.diablo.immortal" || len(groups[0].Images) != 2 {
		t.Fatalf("group[0] = %+v", groups[0])
	}
	if groups[1].Date != "2026-12-11" || groups[1].Game != "Monster Hunter Outlanders" || len(groups[1].Images) != 1 {
		t.Fatalf("group[1] = %+v", groups[1])
	}
}

func TestScanAndroidDirMatchesMixedSeparatorOverrides(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"Screenshot_20261212_134844_com_square_enix_android_googleplay_DD_OriginUnityPlayer.jpg",
		"Screenshot_20261212_205601_com_square_enix_android_googleplay_DD.png",
		"Screenshot_20261213_090000_com_square_enix_android_googleplay_ff7ecww_UnityPlayerActivity.jpg",
		"Screenshot_20261213_100000_com_foo_bar_MainActivity.png",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("img"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	overrides := map[string]string{
		"com.square_enix.android_googleplay.DD":      "Dissidia Duellum: Final Fantasy",
		"com.square_enix.android_googleplay.ff7ecww": "FINAL FANTASY VII EVER CRISIS",
		// A shorter package must not capture a longer one whose next segment is lowercase.
		"com.foo": "Wrong Game",
	}

	screenshots, ignored, err := ScanAndroidDir(dir, nil, overrides)
	if err != nil {
		t.Fatal(err)
	}
	if len(ignored) != 0 {
		t.Fatalf("ignored = %v", ignored)
	}
	want := map[string]string{
		files[0]: "Dissidia Duellum: Final Fantasy",
		files[1]: "Dissidia Duellum: Final Fantasy",
		files[2]: "FINAL FANTASY VII EVER CRISIS",
		files[3]: "",
	}
	if len(screenshots) != len(want) {
		t.Fatalf("got %d screenshots, want %d", len(screenshots), len(want))
	}
	for _, s := range screenshots {
		name := filepath.Base(s.FilePath)
		if s.Query != want[name] {
			t.Errorf("%s: Query = %q, want %q", name, s.Query, want[name])
		}
	}
}

func TestLookupOverridePrefersLongestKey(t *testing.T) {
	overrides := map[string]string{
		"com_square_enix_android_googleplay":    "Generic Square Enix",
		"com.square_enix.android_googleplay.DD": "Dissidia Duellum: Final Fantasy",
	}
	got, ok := lookupOverride(overrides, "com_square_enix_android_googleplay_DD",
		"com_square_enix_android_googleplay")
	if !ok || got != "Dissidia Duellum: Final Fantasy" {
		t.Fatalf("lookupOverride = %q, %v", got, ok)
	}
}
