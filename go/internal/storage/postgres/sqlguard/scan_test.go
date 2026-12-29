// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// minMigrationsSQLFiles keeps SQL directory sweeps from passing vacuously if a
// root path drifts.
const (
	minMigrationsSQLFiles = 4 // Wave 2A v1 baselines: 001+002+003+deferred variant
)

// repoRootFromTest resolves the repository root from
// go/internal/storage/postgres/sqlguard and verifies go/go.mod exists there.
func repoRootFromTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	root := filepath.Clean(filepath.Join(dir, "..", "..", "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go", "go.mod")); err != nil {
		t.Fatalf("resolved repo root %q missing go/go.mod: %v", root, err)
	}
	return root
}

// collectSQLFiles recursively collects every .sql file under root, sorted.
func collectSQLFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk SQL root %s: %v", root, err)
	}
	sort.Strings(files)
	return files
}

// parseMigrationNumber parses the leading numeric prefix of a migration file
// basename (for example "525_foo.sql" -> 525, "525b_foo.sql" -> 525).
func parseMigrationNumber(filename string) (int, bool) {
	base := filepath.Base(filename)
	end := 0
	for end < len(base) && base[end] >= '0' && base[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(base[:end])
	if err != nil {
		return 0, false
	}
	return n, true
}

// evaluateAllowlistRatchet enforces a strict exact-count burn-down ratchet:
//   - any unlisted file with actual > 0 fails;
//   - any listed file with actual > allowed fails;
//   - any listed file with actual < allowed fails (forces lowering or removing
//     the allowlist entry immediately so burned-down sites can never silently
//     regress back up to the old ceiling).
func evaluateAllowlistRatchet(actual map[string]int, allowlist map[string]int) []string {
	keys := make(map[string]struct{}, len(actual)+len(allowlist))
	for k := range actual {
		keys[k] = struct{}{}
	}
	for k := range allowlist {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var violations []string
	for _, file := range sorted {
		got := actual[file]
		allowed, listed := allowlist[file]
		switch {
		case !listed && got > 0:
			violations = append(violations, fmt.Sprintf("%s: unlisted file has %d match(es)", file, got))
		case listed && got > allowed:
			violations = append(violations, fmt.Sprintf("%s: match count increased to %d (allowlist ceiling %d)", file, got, allowed))
		case listed && got == 0:
			violations = append(violations, fmt.Sprintf("%s: stale allowlist entry (allowlist %d, actual 0); remove it to lock in burn-down", file, allowed))
		case listed && got < allowed:
			violations = append(violations, fmt.Sprintf("%s: match count decreased to %d (allowlist %d); lower allowlist to lock in burn-down", file, got, allowed))
		}
	}
	return violations
}

func collapseWhitespace(s string, maxLen int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if maxLen > 0 && len(collapsed) > maxLen {
		return collapsed[:maxLen] + "..."
	}
	return collapsed
}

func TestParseMigrationNumber(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		want   int
		wantOK bool
	}{
		{"525_new.sql", 525, true},
		{"525b_followup.sql", 525, true},
		{"003b_eshu_search_index.sql", 3, true},
		{"524_fact_records_partition_cutover.sql", 524, true},
		{"README.md", 0, false},
		{"no_prefix.sql", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseMigrationNumber(tc.name)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("parseMigrationNumber(%q) = (%d, %v), want (%d, %v)", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestEvaluateAllowlistRatchet(t *testing.T) {
	t.Parallel()
	allow := map[string]int{"a.go": 2, "b.go": 1}

	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2, "b.go": 1}, allow); len(v) != 0 {
		t.Fatalf("exact match failed: %v", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 1, "b.go": 1}, allow); len(v) != 1 || !strings.Contains(v[0], "decreased") {
		t.Fatalf("partial burn-down violations = %v, want 1 decreased failure", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2, "b.go": 1, "c.go": 1}, allow); len(v) != 1 || !strings.Contains(v[0], "unlisted") {
		t.Fatalf("unlisted file violations = %v, want 1 unlisted failure", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 3, "b.go": 1}, allow); len(v) != 1 || !strings.Contains(v[0], "increased") {
		t.Fatalf("count increase violations = %v, want 1 increase failure", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2}, allow); len(v) != 1 || !strings.Contains(v[0], "stale") {
		t.Fatalf("stale allowlist violations = %v, want 1 stale failure", v)
	}
}
