package internal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeGameFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Python-style: escaped é, keys out of order, empty sessions.
	messy := write("pokemon-red.json", `{"name": "Pok\u00e9mon Red", "slug": "pokemon-red", "platforms": ["Game Boy"], "sessions": []}`)
	// Unknown field: must be left alone.
	unknown := write("mystery.json", `{"slug": "mystery", "name": "Mystery", "mood": "spooky"}`)
	// Already canonical.
	if err := writeJSONFile(filepath.Join(dir, "tidy.json"), GameFile{Slug: "tidy", Name: "Tidy"}); err != nil {
		t.Fatal(err)
	}

	res, err := NormalizeGameFiles(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rewritten) != 1 || res.Unchanged != 1 || len(res.Skipped) != 1 {
		t.Fatalf("dry run = %+v", res)
	}
	if raw, _ := os.ReadFile(messy); !strings.Contains(string(raw), `\u00e9`) {
		t.Fatalf("dry run wrote %s", messy)
	}

	res, err = NormalizeGameFiles(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Skipped[unknown], "mood") {
		t.Errorf("skipped = %v, want mystery.json for its mood field", res.Skipped)
	}
	raw, _ := os.ReadFile(messy)
	want := "{\n  \"slug\": \"pokemon-red\",\n  \"name\": \"Pokémon Red\",\n  \"ids\": {},\n  \"platforms\": [\n    \"Game Boy\"\n  ]\n}\n"
	if string(raw) != want {
		t.Errorf("normalized file =\n%s\nwant\n%s", raw, want)
	}
	if raw, _ := os.ReadFile(unknown); !strings.Contains(string(raw), "spooky") {
		t.Errorf("file with an unknown field was rewritten")
	}
	// Second run: nothing left to do.
	if res, _ := NormalizeGameFiles(dir, false); len(res.Rewritten) != 0 || res.Unchanged != 2 {
		t.Errorf("second run = %+v", res)
	}
}
