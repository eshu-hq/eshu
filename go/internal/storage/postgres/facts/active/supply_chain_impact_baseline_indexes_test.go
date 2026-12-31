// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// supplyChainImpactBaselineIndex is one index the bootstrapped schema carries
// for a catalog index name, with the DDL that rebuilds it.
type supplyChainImpactBaselineIndex struct {
	Name       string
	Definition string
}

// supplyChainImpactBaselineIndexes resolves a catalog index name to the
// indexes the bootstrap actually creates for it. The baseline keeps most
// catalog indexes under their own name on one fact_records leaf, but the
// partitioned foreign-key guard exists only as per-leaf indexes named
// <name>_<leaf>, truncated to PostgreSQL's 63-byte identifier limit (the
// catalog tests record this as a retired parent anchor). A plan reports the
// stored leaf name, so an anchor check, a drop, and a rebuild have to work on
// the resolved names, not on the catalog's parent name.
func supplyChainImpactBaselineIndexes(t *testing.T, ctx context.Context, database *sql.DB, name string) []supplyChainImpactBaselineIndex {
	t.Helper()
	candidates := []string{truncateIdentifier(name)}
	for _, leaf := range cveStatsFactRecordsLeaves {
		candidates = append(candidates, truncateIdentifier(name+"_"+leaf))
	}
	var found []supplyChainImpactBaselineIndex
	for _, candidate := range candidates {
		var definition string
		err := database.QueryRowContext(ctx, `
SELECT pg_get_indexdef(index_class.oid)
FROM pg_class AS index_class
JOIN pg_index AS idx ON idx.indexrelid = index_class.oid
WHERE index_class.relname = $1
  AND index_class.relnamespace = current_schema()::regnamespace
  AND NOT index_class.relispartition`, candidate).Scan(&definition)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			t.Fatalf("look up baseline index %s: %v", candidate, err)
		}
		found = append(found, supplyChainImpactBaselineIndex{Name: candidate, Definition: definition})
	}
	return found
}

// supplyChainImpactExpandAnchors returns the given anchors plus every baseline
// index each resolves to, so a plan that reads a leaf-local guard index counts
// as anchored on the catalog's guard anchor.
func supplyChainImpactExpandAnchors(t *testing.T, ctx context.Context, database *sql.DB, anchors []string) []string {
	t.Helper()
	expanded := append([]string(nil), anchors...)
	for _, anchor := range anchors {
		for _, index := range supplyChainImpactBaselineIndexes(t, ctx, database, anchor) {
			expanded = append(expanded, index.Name)
		}
	}
	return expanded
}

// supplyChainImpactDropBaselineIndexes drops every resolved index.
func supplyChainImpactDropBaselineIndexes(t *testing.T, ctx context.Context, database *sql.DB, indexes []supplyChainImpactBaselineIndex) {
	t.Helper()
	for _, index := range indexes {
		supplyChainImpactExecAnalyze(t, ctx, database, "DROP INDEX "+index.Name)
	}
}

// supplyChainImpactRebuildBaselineIndexes recreates every resolved index from
// the definition read before the drop, and returns their combined size.
func supplyChainImpactRebuildBaselineIndexes(t *testing.T, ctx context.Context, database *sql.DB, indexes []supplyChainImpactBaselineIndex) int64 {
	t.Helper()
	var total int64
	for _, index := range indexes {
		supplyChainImpactExecAnalyze(t, ctx, database, index.Definition)
		var size int64
		if err := database.QueryRowContext(ctx, "SELECT pg_relation_size($1::regclass)", index.Name).Scan(&size); err != nil {
			t.Fatalf("size of %s: %v", index.Name, err)
		}
		total += size
	}
	return total
}

// truncateIdentifier applies PostgreSQL's 63-byte identifier limit.
func truncateIdentifier(name string) string {
	return name[:min(len(name), 63)]
}
