// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestHolderCoveringPairIndexesStayUnbuilt pins the H-3 verdict for #10643:
// the covering pair-arm indexes fact_records_sci_cve_scope_gen_idx
// (((payload->>'cve_id'), scope_id, generation_id)) and the advisory twin
// fact_records_sci_adv_scope_gen_idx stay unbuilt. The #10564 gate priced
// them as no-build on economics (no read need at the 25-id design chunk
// against a ~6.5-11 GB permanent pair cost). The #10643 lane re-fired the
// gate on real guard pressure (hot-CVE holder reads near the 10 s guard)
// and proved the prescribed shape cannot deliver the required plan:
// on PostgreSQL 18.6 the planner generates no index-only path for a query
// that filters on an indexed expression ((payload->>'cve_id') = ANY(...)),
// so the arms keep their heap fetches with or without the pair (its live
// test was retired with the fact-based holder reads in #11197). A follow-up
// that changes the mechanism (a generated column plus query rewrite, or a
// planner behavior change) revises this test with its migration in the same
// change.
func TestHolderCoveringPairIndexesStayUnbuilt(t *testing.T) {
	t.Parallel()

	const (
		cveCovering = "fact_records_sci_cve_scope_gen_idx"
		advCovering = "fact_records_sci_adv_scope_gen_idx"
	)

	corpus := []string{factRecordSchemaSQL}
	for _, definition := range BootstrapDefinitions() {
		corpus = append(corpus, definition.SQL)
	}

	// No-build pin: neither covering index may appear in bootstrap or any
	// migration. A follow-up that proves a buildable shape revises this
	// assertion with its migration.
	for _, sql := range corpus {
		for _, wantAbsent := range []string{cveCovering, advCovering} {
			if strings.Contains(sql, wantAbsent) {
				t.Fatalf("covering index %s present in schema corpus; H-3 verdict (#10643) is no-build "+
					"(update this test with the new proof):\n%.200s",
					wantAbsent, sql)
			}
		}
	}

	// Premise pin: migrations 392/397/398 (#11937) retired the legacy
	// fact_records lookup pair after migration 358 moved holder reads to
	// supply_chain_impact_finding_supports and migrations 380/381 (#10643)
	// built the covering supports-table indexes. Pin both that the retired
	// fact_records lookup pair is absent from live factRecordSchemaSQL and
	// that the live supports-table covering indexes remain in BootstrapDefinitions.
	for _, retired := range []string{
		"fact_records_supply_chain_impact_lookup_idx",
		"fact_records_supply_chain_impact_advisory_lookup_idx",
	} {
		if strings.Contains(factRecordSchemaSQL, retired) {
			t.Fatalf("retired lookup index %s re-appeared in live factRecordSchemaSQL; re-price H-3", retired)
		}
	}
	joined := strings.Join(corpus, "\n")
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"cve_supports", []string{
			"supply_chain_impact_finding_supports_cve_scope_gen_idx",
			"cve_id",
		}},
		{"advisory_supports", []string{
			"supply_chain_impact_finding_supports_advisory_scope_gen_idx",
			"advisory_id",
		}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(joined, want) {
				t.Fatalf("%s lookup premise changed: corpus missing %q; re-price H-3", tc.name, want)
			}
		}
	}
}
