// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	storageLayeringAllowlistPath = "go/internal/invariants/testdata/storage_upward_imports_allowlist.tsv"

	// Shrink-only ceiling on pre-existing upward production imports from
	// go/internal/storage/** into upper architecture layers. Wave 1 inverted
	// every movable symbol onto go/internal/contract/** ports, the
	// go/internal/facts/supply/impact snapshot DTOs, and leaf-tuple seams; no
	// pairs remain. Never raise this ceiling: a new upward import needs a
	// fresh design, not a wider allowlist.
	maxStorageUpwardImportPairs = 0
)

var storageForbiddenUpperPrefixes = []string{
	"github.com/eshu-hq/eshu/go/internal/reducer",
	"github.com/eshu-hq/eshu/go/internal/projector",
	"github.com/eshu-hq/eshu/go/internal/collector",
	"github.com/eshu-hq/eshu/go/internal/coordinator",
	"github.com/eshu-hq/eshu/go/internal/runtime",
	"github.com/eshu-hq/eshu/go/internal/testutil",
	"github.com/eshu-hq/eshu/go/internal/relationships",
	"github.com/eshu-hq/eshu/go/internal/correlation",
}

type storageImportPair struct {
	importer string
	imported string
}

func isForbiddenStorageImport(imp string) bool {
	for _, prefix := range storageForbiddenUpperPrefixes {
		if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
			return true
		}
	}
	return false
}

func parseStorageLayeringAllowlist(data []byte) (map[storageImportPair]bool, error) {
	allowed := map[storageImportPair]bool{}
	for idx, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 2 {
			return nil, fmt.Errorf("allowlist line %d: got %d columns, want 2", idx+1, len(cols))
		}
		pair := storageImportPair{importer: cols[0], imported: cols[1]}
		if allowed[pair] {
			return nil, fmt.Errorf("allowlist line %d: duplicate pair %s -> %s", idx+1, pair.importer, pair.imported)
		}
		allowed[pair] = true
	}
	return allowed, nil
}

func storageLayeringProblems(root string, allowed map[storageImportPair]bool, maxPairs int) ([]string, error) {
	files, err := goFiles(root, "go/internal/storage", true)
	if err != nil {
		return nil, err
	}
	used := map[storageImportPair]bool{}
	var problems []string
	for _, file := range files {
		if file.isTest() {
			continue
		}
		importer := filepath.ToSlash(filepath.Dir(file.name))
		for _, spec := range file.ast.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file.name, err)
			}
			if !isForbiddenStorageImport(imp) {
				continue
			}
			relImported := strings.TrimPrefix(imp, "github.com/eshu-hq/eshu/")
			pair := storageImportPair{importer: importer, imported: relImported}
			if allowed[pair] {
				used[pair] = true
				continue
			}
			problems = append(problems, fmt.Sprintf("%s imports forbidden upper-layer package %s (invert onto go/internal/contract/*)", file.at(spec), relImported))
		}
	}
	for pair := range allowed {
		if !used[pair] {
			problems = append(problems, fmt.Sprintf("stale allowlist entry %s -> %s no longer imported; remove it from %s and lower maxStorageUpwardImportPairs",
				pair.importer, pair.imported, storageLayeringAllowlistPath))
		}
	}
	if len(allowed) > maxPairs {
		problems = append(problems, fmt.Sprintf("allowlist holds %d pairs, exceeds shrink-only ceiling %d", len(allowed), maxPairs))
	}
	slices.Sort(problems)
	return problems, nil
}

// TestStorageHasNoUpwardImports enforces the 4-layer DAG boundary between
// Layer 1 storage (go/internal/storage/**) and upper layers
// (reducer, projector, collector, coordinator, runtime, testutil,
// relationships, correlation). No violations remain: the allowlist is empty
// and the ceiling is zero (see the allowlist header).
func TestStorageHasNoUpwardImports(t *testing.T) {
	t.Parallel()
	allowed, err := parseStorageLayeringAllowlist(readRepoFile(t, storageLayeringAllowlistPath))
	if err != nil {
		t.Fatal(err)
	}
	problems, err := storageLayeringProblems(repoRoot, allowed, maxStorageUpwardImportPairs)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
}
