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
// discipline "N migration rows" figure matches the embedded top-level *.sql
// count in the pinned github.com/eshu-hq/eshu/go parent module (resolved via
// GOWORK=off go list). Markdown files (such as README.md) are intentionally
// not read from Go tests to satisfy TestDocsTestInputsStayCode.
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
	migDir := filepath.Join(parentDir, "internal", "storage", "postgres", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		return 0, fmt.Errorf("read pinned migrations dir %s: %w", migDir, err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			count++
		}
	}
	if count == 0 {
		return 0, fmt.Errorf("no *.sql migrations found in %s", migDir)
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
