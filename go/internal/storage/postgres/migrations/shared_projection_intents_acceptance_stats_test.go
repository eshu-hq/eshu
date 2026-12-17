// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

// TestSharedProjectionIntentsAcceptanceStatsMigrationExists pins #12926's
// statistics object: functional-dependency statistics on the five run-key
// columns of shared_projection_intents. Without it the planner multiplies the
// independent selectivities of scope_id, acceptance_unit_id, source_run_id,
// generation_id, and projection_domain, estimates rows=1 per run, and prices
// the reachability loader's per-domain backward LIMIT-1 probe on
// shared_projection_intents_acceptance_completed_idx as an exact tie with the
// acceptance_lookup_idx heap walk.
//
// The object is dependencies-only, following migration 165: the #12926 proof
// measured the same per-run estimate (294 against 298 rows) with and without
// ndistinct, and ndistinct only feeds GROUP BY estimates no reader of these
// columns needs.
func TestSharedProjectionIntentsAcceptanceStatsMigrationExists(t *testing.T) {
	t.Parallel()

	const wantFile = "522_shared_projection_intents_acceptance_stats.sql"
	defs := BootstrapDefinitions()
	var found *Definition
	for i := range defs {
		if strings.HasSuffix(defs[i].Path, "/"+wantFile) {
			found = &defs[i]
		}
	}
	if found == nil {
		t.Fatalf("bootstrap has no %s: #12926 needs dependency statistics on the shared_projection_intents run key", wantFile)
	}
	const wantStatement = "CREATE STATISTICS IF NOT EXISTS shared_projection_intents_acceptance_domain_stats\n" +
		"    (dependencies) ON scope_id, acceptance_unit_id, source_run_id, generation_id, projection_domain\n" +
		"    FROM shared_projection_intents;\n"
	if !strings.Contains(found.SQL, wantStatement) {
		t.Errorf("%s does not contain the statistics statement:\n%s", wantFile, wantStatement)
	}
	if !strings.Contains(found.SQL, "\nANALYZE shared_projection_intents;\n") {
		t.Errorf("%s does not ANALYZE shared_projection_intents after creating the object", wantFile)
	}
	// Code lines only: the comments name the other kinds to explain the
	// exclusion, the statement itself must not request them.
	for line := range strings.Lines(found.SQL) {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "--") {
			continue
		}
		for _, banned := range []string{"ndistinct", "mcv", "CONCURRENTLY", "INDEX"} {
			if strings.Contains(code, banned) {
				t.Errorf("%s statement line %q contains %q: the object is dependencies-only and adds no index", wantFile, code, banned)
			}
		}
	}
}
