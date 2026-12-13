package internal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestEnsureCoverPrefersSteamAndReusesDiskCache(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/105600/library_600x900_2x.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte("fake-jpeg-bytes"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	origSteam, origIGDB := steamCoverBaseURL, igdbCoverBaseURL
	steamCoverBaseURL = srv.URL
	igdbCoverBaseURL = srv.URL + "/igdb"
	defer func() {
		steamCoverBaseURL, igdbCoverBaseURL = origSteam, origIGDB
		ResetCoverCache()
	}()
	ResetCoverCache()

	rel, err := EnsureCover("Terraria", "105600", "co1234")
	if err != nil {
		t.Fatalf("EnsureCover error: %v", err)
	}
	if rel != "images/covers/terraria.jpg" {
		t.Fatalf("rel = %q, want images/covers/terraria.jpg", rel)
	}
	if _, err := os.Stat(filepath.Join("static", rel)); err != nil {
		t.Fatalf("expected cached cover on disk: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP request, got %d", hits.Load())
	}

	// Second call should reuse disk cache with zero HTTP calls.
	rel2, err := EnsureCover("Terraria", "105600", "co1234")
	if err != nil || rel2 != rel {
		t.Fatalf("second EnsureCover = (%q, %v), want (%q, nil)", rel2, err, rel)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected disk cache hit (still 1 HTTP request), got %d", hits.Load())
	}
}

func TestEnsureCoverFallsBackToIGDBAndCachesMisses(t *testing.T) {
	tmp := t.TempDir()
	origWD, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/igdb/t_cover_big_2x/co9999.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte("igdb-cover"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	origSteam, origIGDB := steamCoverBaseURL, igdbCoverBaseURL
	steamCoverBaseURL = srv.URL
	igdbCoverBaseURL = srv.URL + "/igdb"
	defer func() {
		steamCoverBaseURL, igdbCoverBaseURL = origSteam, origIGDB
		ResetCoverCache()
	}()
	ResetCoverCache()

	rel, err := EnsureCover("Monster Hunter Now", "", "co9999")
	if err != nil {
		t.Fatalf("EnsureCover IGDB fallback error: %v", err)
	}
	if rel != "images/covers/monster-hunter-now.jpg" {
		t.Fatalf("rel = %q", rel)
	}

	// Missing game should be cached in memory so second call makes 0 extra HTTP requests.
	hitsBefore := hits.Load()
	if _, err := EnsureCover("Unknown Game", "999999", ""); err != ErrCoverNotFound {
		t.Fatalf("expected ErrCoverNotFound, got %v", err)
	}
	hitsAfterFirstMiss := hits.Load()
	if hitsAfterFirstMiss <= hitsBefore {
		t.Fatalf("expected at least 1 HTTP request on first miss")
	}
	if _, err := EnsureCover("Unknown Game", "999999", ""); err != ErrCoverNotFound {
		t.Fatalf("expected cached ErrCoverNotFound, got %v", err)
	}
	if hits.Load() != hitsAfterFirstMiss {
		t.Fatalf("expected miss cache to avoid repeat HTTP requests (%d -> %d)", hitsAfterFirstMiss, hits.Load())
	}
}
