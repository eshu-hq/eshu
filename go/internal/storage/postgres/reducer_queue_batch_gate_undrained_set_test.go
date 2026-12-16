// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

// TestClaimGateAndCheckpointShareOneUndrainedSet pins the eshu-hq/eshu#11380
// single-helper contract: the batch-claim gate CTE and the checkpoint family
// read project their own columns over the same undrained-generation row
// source, verbatim. The core names the set both sides mean by "undrained
// generation of an incomplete year" (every older live window of the year's
// baseline family); neither side may restate its fences. A re-split that
// inlines a divergent copy on either side fails here before it can drift the
// two definitions apart again the way eshu-hq/eshu#11366 did.
func TestClaimGateAndCheckpointShareOneUndrainedSet(t *testing.T) {
	t.Parallel()

	core := vulnerabilitystore.NVDBaselineUndrainedGenerationRowsSQL
	if strings.TrimSpace(core) == "" {
		t.Fatal("undrained-generation row source is blank; the gate and the family read share nothing")
	}
	if !strings.Contains(claimReducerWorkBatchQuery, core) {
		t.Fatal("batch claim no longer embeds the shared undrained-generation row source verbatim; " +
			"the gate CTE re-split its definition")
	}
	//nolint:gocritic // argOrder: the family query is the haystack and the shared core the needle; the heuristic reads the qualified query name as the shorter match.
	if !strings.Contains(vulnerabilitystore.NVDBaselineUndrainedGenerationsQuery, core) {
		t.Fatal("checkpoint family query no longer embeds the shared undrained-generation row source verbatim; " +
			"the probe path re-split its definition")
	}
}

func checkNVDBaselinePartialIndexPredicate(rowSourceSQL, migrationSQL string) error {
	normalizedQuery := strings.Join(strings.Fields(rowSourceSQL), " ")
	normalizedDDL := strings.Join(strings.Fields(stripSQLComments(migrationSQL)), " ")
	requiredPairs := [][2]string{
		{"work.stage = 'reducer'", "stage = 'reducer'"},
		{"work.status IN ('pending', 'retrying', 'claimed', 'running')", "status IN ('pending', 'retrying', 'claimed', 'running')"},
		{"work.generation_id <> ''", "generation_id <> ''"},
		{"strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1", "strpos(scope_id, 'vuln-intel://nvd/_baseline/') = 1"},
	}
	if !strings.Contains(normalizedDDL, `CREATE INDEX CONCURRENTLY IF NOT EXISTS fact_work_items_nvd_baseline_live_idx ON fact_work_items (scope_id COLLATE "C", generation_id)`) {
		return fmt.Errorf("migration DDL missing fact_work_items_nvd_baseline_live_idx definition: %s", normalizedDDL)
	}
	for _, pair := range requiredPairs {
		if !strings.Contains(normalizedQuery, pair[0]) {
			return fmt.Errorf("NVDBaselineUndrainedGenerationRowsSQL missing predicate %q", pair[0])
		}
		if !strings.Contains(normalizedDDL, pair[1]) {
			return fmt.Errorf("migration 510 DDL missing matching predicate %q", pair[1])
		}
	}
	return nil
}

// TestNVDBaselineUndrainedGenerationMatchesPartialIndexPredicate pins the
// #11941 Wave 16A contract: NVDBaselineUndrainedGenerationRowsSQL carries the
// exact static prefix and liveliness predicates matching migration 510's
// fact_work_items_nvd_baseline_live_idx so PostgreSQL can prove the partial
// index for both gate_waited_generations and NVDBaselineUndrainedGenerationsQuery.
// Removing the static prefix predicate must fail RED.
func TestNVDBaselineUndrainedGenerationMatchesPartialIndexPredicate(t *testing.T) {
	t.Parallel()

	var migrationSQL string
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Name == "fact_work_items_nvd_baseline_live_idx" {
			migrationSQL = def.SQL
			break
		}
	}
	if migrationSQL == "" {
		t.Fatal("BootstrapDefinitions() missing fact_work_items_nvd_baseline_live_idx migration")
	}
	core := vulnerabilitystore.NVDBaselineUndrainedGenerationRowsSQL
	if err := checkNVDBaselinePartialIndexPredicate(core, migrationSQL); err != nil {
		t.Fatal(err)
	}
	// Seeded RED mutant: dropping the static baseline prefix breaks the guard.
	const staticPrefix = "AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1"
	mutated := strings.Replace(core, staticPrefix, "", 1)
	if mutated == core {
		t.Fatalf("seeded mutant anchor %q not found in NVDBaselineUndrainedGenerationRowsSQL", staticPrefix)
	}
	if err := checkNVDBaselinePartialIndexPredicate(mutated, migrationSQL); err == nil {
		t.Fatal("seeded mutant without static baseline prefix passed predicate guard")
	}
}
