package internal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// NormalizeResult lists the game files NormalizeGameFiles rewrote, and those
// it left alone because rewriting them would change their data.
type NormalizeResult struct {
	Rewritten []string
	Unchanged int
	Skipped   map[string]string // file -> reason
}

// NormalizeGameFiles rewrites every game file in dir in the canonical form
// WriteGameFile produces (struct field order, raw UTF-8 instead of \u
// escapes, empty values left out), so files written by other tools stop
// causing noisy diffs the next time Paleoplay touches them. A file is only
// rewritten when its data is unchanged apart from empty values; anything
// else (an unknown field, say) is skipped and reported. With dryRun, nothing
// is written.
func NormalizeGameFiles(dir string, dryRun bool) (NormalizeResult, error) {
	res := NormalizeResult{Skipped: make(map[string]string)}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return res, err
	}
	sort.Strings(paths)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return res, err
		}
		var g GameFile
		if err := json.Unmarshal(raw, &g); err != nil {
			res.Skipped[path] = fmt.Sprintf("could not parse: %v", err)
			continue
		}
		canonical, err := json.MarshalIndent(g, "", "  ")
		if err != nil {
			return res, fmt.Errorf("could not marshal %s: %w", path, err)
		}
		canonical = append(canonical, '\n')
		if bytes.Equal(raw, canonical) {
			res.Unchanged++
			continue
		}
		if reason := normalizeLoss(raw, canonical); reason != "" {
			res.Skipped[path] = reason
			continue
		}
		if !dryRun {
			if err := os.WriteFile(path, canonical, 0666); err != nil {
				return res, fmt.Errorf("could not write %s: %w", path, err)
			}
		}
		res.Rewritten = append(res.Rewritten, path)
	}
	return res, nil
}

// normalizeLoss compares two JSON documents ignoring key order, formatting
// and empty values, and describes the first difference ("" when none).
func normalizeLoss(before, after []byte) string {
	var a, b any
	if err := json.Unmarshal(before, &a); err != nil {
		return err.Error()
	}
	if err := json.Unmarshal(after, &b); err != nil {
		return err.Error()
	}
	a, b = pruneEmptyJSON(a), pruneEmptyJSON(b)
	if reflect.DeepEqual(a, b) {
		return ""
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		var diffs []string
		for k, v := range am {
			if !reflect.DeepEqual(v, bm[k]) {
				diffs = append(diffs, k)
			}
		}
		for k := range bm {
			if _, ok := am[k]; !ok {
				diffs = append(diffs, k)
			}
		}
		sort.Strings(diffs)
		return "would change " + strings.Join(diffs, ", ")
	}
	return "would change the file's data"
}

// pruneEmptyJSON drops null, "", 0, false, [] and {} values (what omitempty
// leaves out) from decoded JSON, recursively.
func pruneEmptyJSON(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if p := pruneEmptyJSON(val); p != nil {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(t) == 0 {
			return nil
		}
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = pruneEmptyJSON(val)
		}
		return out
	case string:
		if t == "" {
			return nil
		}
	case float64:
		if t == 0 {
			return nil
		}
	case bool:
		if !t {
			return nil
		}
	}
	return v
}
