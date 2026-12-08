// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestDocGoMigrationCountMatchesPinnedParent verifies that doc.go's Module
// discipline "N migration rows" figure matches the embedded migrations count
// in the pinned github.com/eshu-hq/eshu/go parent module (resolved via
// GOWORK=off go list, matching migrations.BootstrapDefinitions' NNN_*.sql
// selection rules).
func TestDocGoMigrationCountMatchesPinnedParent(t *testing.T) {
	wantCount, err := pinnedParentMigrationCount()
	if err != nil {
		t.Fatal(err)
	}
	docRaw, err := os.ReadFile("doc.go")
	if err != nil {
		t.Fatalf("read doc.go: %v", err)
	}
	if err := checkDocGoMigrationCount(string(docRaw), wantCount); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		docText   string
		wantCount int
		wantErr   bool
	}{
		{
			name:      "matching migration row count",
			docText:   "// Module discipline: parent pins main, and 477 migration rows (+1).\n// Observability: pure delegation.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   false,
		},
		{
			name:      "stale 476 migration row count rejected",
			docText:   "// Module discipline: parent pins main, and 476 migration rows (+1).\n// Observability: pure delegation.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   true,
		},
		{
			name:      "seeded 999 migration row count rejected",
			docText:   "// Module discipline: parent pins main, and 999 migration rows (+9).\n// Observability: pure delegation.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   true,
		},
		{
			name:      "missing migration row count rejected",
			docText:   "// Module discipline: parent pins main without count.\n// Observability: pure delegation.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   true,
		},
		{
			name:      "duplicated migration row count rejected",
			docText:   "// Module discipline: 477 migration rows and 477 migration rows.\n// Observability: pure delegation.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   true,
		},
		{
			name:      "count outside Module discipline ignored",
			docText:   "// Module discipline: parent pins main without count.\n// Observability: 477 migration rows.\npackage coreserve\n",
			wantCount: 477,
			wantErr:   true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkDocGoMigrationCount(tc.docText, tc.wantCount); (err != nil) != tc.wantErr {
				t.Fatalf("%q: err=%v wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

// TestReadmeMigrationCountMatchesPinnedParent ensures go/coreserve/README.md
// (enrolled in specs/ci-docs-lockstep-paths.txt) keeps both its latest release
// Migration ledger figure and its Versioning step-1 pin/count in lockstep with
// go.mod and the pinned parent module's embedded migrations.
func TestReadmeMigrationCountMatchesPinnedParent(t *testing.T) {
	goModRaw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	wantPin, err := standaloneParentPseudoVersion(string(goModRaw))
	if err != nil {
		t.Fatal(err)
	}
	wantCount, err := pinnedParentMigrationCount()
	if err != nil {
		t.Fatal(err)
	}
	readmeRaw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	if err := checkReadmePinAndMigrationCount(string(readmeRaw), wantPin, pinnedCoreserveRelease, wantCount); err != nil {
		t.Fatal(err)
	}

	const validReadme = `## v0.9.10 (tag pending)

- **Migration ledger (` + "`476 -> 477`" + ` rows, +1):** embeds migration ` + "`452`" + `.

## Versioning

1. This module's parent require pins main commit ` + "`9f4dc03f254b`" + `
   (` + "`v0.0.0-20261207234405-9f4dc03f254b`" + `), and 477 migration ledger
   rows (+1 over ` + "`v0.9.9`" + `).
`
	cases := []struct {
		name    string
		readme  string
		wantErr bool
	}{
		{"matching README pin and counts", validReadme, false},
		{"stale release ledger count rejected", strings.Replace(validReadme, "476 -> 477", "475 -> 476", 1), true},
		{"stale Versioning count rejected", strings.Replace(validReadme, "477 migration ledger", "476 migration ledger", 1), true},
		{"stale Versioning pin rejected", strings.Replace(validReadme, "v0.0.0-20261207234405-9f4dc03f254b", "v0.0.0-20261207193737-b0ace498de8c", 1), true},
		{"stale Versioning commit rejected", strings.Replace(validReadme, "pins main commit `9f4dc03f254b`", "pins main commit `b0ace498de8c`", 1), true},
		{"missing release section rejected", strings.Replace(validReadme, "## v0.9.10", "## v0.9.9", 1), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkReadmePinAndMigrationCount(tc.readme, "v0.0.0-20261207234405-9f4dc03f254b", "v0.9.10", 477)
			if (err != nil) != tc.wantErr {
				t.Fatalf("%q: err=%v wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

// TestCountMigrationsDirSkipsUnderscorelessSQL verifies countMigrationsDir
// matches migrations.BootstrapDefinitions' NNN_*.sql selection rule.
func TestCountMigrationsDirSkipsUnderscorelessSQL(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"001_first.sql", "002_second.sql", "scratch.sql", "README.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("-- sql\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "003_subdir.sql"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := countMigrationsDir(dir)
	if err != nil {
		t.Fatalf("countMigrationsDir: %v", err)
	}
	if got != 2 {
		t.Fatalf("countMigrationsDir = %d, want 2 (must skip underscoreless .sql, non-.sql, and dirs)", got)
	}
}

func pinnedParentMigrationCount() (int, error) {
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/eshu-hq/eshu/go")
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("go list pinned parent module dir: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	parentDir := strings.TrimSpace(stdout.String())
	if parentDir == "" {
		return 0, fmt.Errorf("go list returned empty Dir for github.com/eshu-hq/eshu/go")
	}
	return countMigrationsDir(filepath.Join(parentDir, "internal", "storage", "postgres", "migrations"))
}

// countMigrationsDir matches go/internal/storage/postgres/migrations/embed.go
// BootstrapDefinitions: top-level non-dir *.sql files containing an '_' prefix
// separator (strings.SplitN(name, "_", 2) has len == 2).
func countMigrationsDir(migDir string) (int, error) {
	entries, err := os.ReadDir(migDir)
	if err != nil {
		return 0, fmt.Errorf("read pinned migrations dir %s: %w", migDir, err)
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		if len(strings.SplitN(name, "_", 2)) < 2 {
			continue
		}
		count++
	}
	if count == 0 {
		return 0, fmt.Errorf("no NNN_*.sql migrations found in %s", migDir)
	}
	return count, nil
}

func checkDocGoMigrationCount(docText string, wantCount int) error {
	const section = "Module discipline:"
	if n := strings.Count(docText, section); n != 1 {
		return fmt.Errorf("doc.go has %d %q sections, want 1", n, section)
	}
	_, sec, _ := strings.Cut(docText, section)
	if beforeObs, _, ok := strings.Cut(sec, "Observability:"); ok {
		sec = beforeObs
	}
	var toks []string
	for _, tok := range strings.Fields(sec) {
		if tok != "//" {
			toks = append(toks, tok)
		}
	}
	var found []int
	for i := 0; i+2 < len(toks); i++ {
		if toks[i+1] == "migration" && strings.TrimRight(toks[i+2], ",.;)") == "rows" {
			n, err := strconv.Atoi(strings.TrimLeft(toks[i], "("))
			if err != nil {
				return fmt.Errorf("doc.go Module discipline migration count token %q is not an integer: %w", toks[i], err)
			}
			found = append(found, n)
		}
	}
	if len(found) != 1 {
		return fmt.Errorf("doc.go Module discipline has %d '<N> migration rows' figures, want 1", len(found))
	}
	if found[0] != wantCount {
		return fmt.Errorf("doc.go Module discipline documents %d migration rows, pinned parent module embeds %d", found[0], wantCount)
	}
	return nil
}

func checkReadmePinAndMigrationCount(readmeText, wantPin, wantVer string, wantCount int) error {
	relHeader := "## " + wantVer
	if n := strings.Count(readmeText, relHeader); n != 1 {
		return fmt.Errorf("README.md has %d %q headings, want 1", n, relHeader)
	}
	_, afterRel, _ := strings.Cut(readmeText, relHeader)
	if nextSec, _, ok := strings.Cut(afterRel, "\n## "); ok {
		afterRel = nextSec
	}
	const ledgerMarker = "Migration ledger ("
	if n := strings.Count(afterRel, ledgerMarker); n != 1 {
		return fmt.Errorf("README.md %q has %d %q entries, want 1", relHeader, n, ledgerMarker)
	}
	_, afterLedger, _ := strings.Cut(afterRel, ledgerMarker)
	ledgerPhrase, _, ok := strings.Cut(afterLedger, "rows")
	if !ok {
		return fmt.Errorf("README.md %q Migration ledger entry missing 'rows'", relHeader)
	}
	ledgerToks := strings.Fields(strings.NewReplacer("`", " ", "->", " ", "(", " ", ")", " ").Replace(ledgerPhrase))
	if len(ledgerToks) == 0 {
		return fmt.Errorf("README.md %q Migration ledger entry missing row count", relHeader)
	}
	gotRelCount, err := strconv.Atoi(ledgerToks[len(ledgerToks)-1])
	if err != nil {
		return fmt.Errorf("README.md %q Migration ledger target count %q is not an integer: %w", relHeader, ledgerToks[len(ledgerToks)-1], err)
	}
	if gotRelCount != wantCount {
		return fmt.Errorf("README.md %q documents %d migration rows, pinned parent embeds %d", relHeader, gotRelCount, wantCount)
	}

	const verHeader = "## Versioning"
	if n := strings.Count(readmeText, verHeader); n != 1 {
		return fmt.Errorf("README.md has %d %q headings, want 1", n, verHeader)
	}
	_, verSec, _ := strings.Cut(readmeText, verHeader)
	if nextSec, _, ok := strings.Cut(verSec, "\n## "); ok {
		verSec = nextSec
	}
	wantSHA := wantPin[strings.LastIndex(wantPin, "-")+1:]
	wantPinPhrase := fmt.Sprintf("pins main commit `%s`", wantSHA)
	if !strings.Contains(verSec, wantPinPhrase) {
		return fmt.Errorf("README.md Versioning section missing %q", wantPinPhrase)
	}
	if !strings.Contains(verSec, fmt.Sprintf("(`%s`)", wantPin)) {
		return fmt.Errorf("README.md Versioning section missing parent pseudo-version (`%s`)", wantPin)
	}
	verToks := strings.Fields(verSec)
	var verCounts []int
	for i := 0; i+3 < len(verToks); i++ {
		if verToks[i+1] == "migration" && verToks[i+2] == "ledger" && strings.TrimRight(verToks[i+3], ",.;)") == "rows" {
			n, err := strconv.Atoi(strings.TrimLeft(verToks[i], "("))
			if err != nil {
				return fmt.Errorf("README.md Versioning migration ledger count %q is not an integer: %w", verToks[i], err)
			}
			verCounts = append(verCounts, n)
		}
	}
	if len(verCounts) != 1 {
		return fmt.Errorf("README.md Versioning has %d '<N> migration ledger rows' figures, want 1", len(verCounts))
	}
	if verCounts[0] != wantCount {
		return fmt.Errorf("README.md Versioning documents %d migration ledger rows, pinned parent embeds %d", verCounts[0], wantCount)
	}
	return nil
}
