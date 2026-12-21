// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

const advIndexArmScanOnlyImageRef = "registry.example.invalid/app:scan-only-no-identity"

// runReadinessImageRefAdvisoryPlanProof verifies #13144 on a live PostgreSQL
// corpus for an image_ref-only request with ZERO rows in
// container_image_identity_current_supports:
//   - empty target_advisory_packages executes 0 fact_records scans in the
//     advisory arms and returns count 0;
//   - populated target_advisory_packages uses both partial package-lookup
//     indexes with zero sequential scans on fact_records and returns the exact
//     advisory count, under both custom and generic plans and both legacy and
//     current queries.
func runReadinessImageRefAdvisoryPlanProof(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	conn *sql.Conn,
	withAuth func([]any) []any,
) {
	t.Helper()

	var supportCount int
	if err := db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM container_image_identity_current_supports WHERE image_ref = $1`,
		advIndexArmScanOnlyImageRef,
	).Scan(&supportCount); err != nil {
		t.Fatalf("count identity supports for %q: %v", advIndexArmScanOnlyImageRef, err)
	}
	if supportCount != 0 {
		t.Fatalf("identity support count for %q = %d, want 0", advIndexArmScanOnlyImageRef, supportCount)
	}

	legacyAdvSQL := advisoryOnlyStatement(t, ListReadinessQuery)
	currentAdvSQL := advisoryOnlyStatement(t, listCurrentReadinessQuery)

	cases := []struct {
		name        string
		target      readinessTarget
		wantIndexes []string
		wantCount   int
	}{
		{
			name:        "image_ref_no_identity_empty_pkgs",
			wantIndexes: nil,
			wantCount:   0,
		},
		{
			name:        "image_ref_no_identity_populated_pkgs",
			target:      readinessTarget{PackageIDs: []string{advIndexArmTargetPkgA, advIndexArmTargetPkgB}},
			wantIndexes: []string{advIndexArmPkgV2Idx, advIndexArmAffectedPkgIdx},
			wantCount:   6,
		},
	}

	for _, tc := range cases {
		query := ReadinessQuery{ImageRef: advIndexArmScanOnlyImageRef}
		baseArgs := readinessArgsForTarget(tc.target, query)
		currArgs := withAuth(baseArgs)

		for _, generic := range []bool{false, true} {
			mode := map[bool]string{false: "custom", true: "generic"}[generic]
			assertAdvisoryCTEPlan(t, ctx, conn, tc.name+"_legacy_"+mode, legacyAdvSQL, baseArgs, tc.wantIndexes, generic)
			assertAdvisoryCTEPlan(t, ctx, conn, tc.name+"_current_"+mode, currentAdvSQL, currArgs, tc.wantIndexes, generic)
		}

		// Explicit EXPLAIN (ANALYZE, FORMAT TEXT) verification on the advisory
		// statement: empty target_advisory_packages has 0 executed fact_records
		// scans; populated target_advisory_packages uses both partial indexes
		// with no executed Seq Scan on fact_records (including partitions).
		planText := explainTextWithArgs(t, ctx, conn, "EXPLAIN (ANALYZE, FORMAT TEXT) "+legacyAdvSQL, baseArgs...)
		var executedFactScans []string
		for _, line := range strings.Split(planText, "\n") {
			if strings.Contains(line, "(never executed)") || !strings.Contains(line, "actual time=") {
				continue
			}
			if strings.Contains(line, "Seq Scan on fact_records") {
				t.Errorf("%s: EXPLAIN (ANALYZE, FORMAT TEXT) executed Seq Scan on fact_records: %s", tc.name, strings.TrimSpace(line))
			}
			if strings.Contains(line, " on fact_records") {
				executedFactScans = append(executedFactScans, strings.TrimSpace(line))
			}
		}
		if len(tc.wantIndexes) == 0 && len(executedFactScans) != 0 {
			t.Errorf("%s: expected 0 executed fact_records scans in EXPLAIN TEXT, got %v", tc.name, executedFactScans)
		}
		for _, wantIdx := range tc.wantIndexes {
			matched := false
			for _, line := range strings.Split(planText, "\n") {
				if strings.Contains(line, wantIdx) && strings.Contains(line, "actual time=") && !strings.Contains(line, "(never executed)") {
					matched = true
					break
				}
			}
			if !matched {
				t.Errorf("%s: EXPLAIN (ANALYZE, FORMAT TEXT) did not execute partial index %q", tc.name, wantIdx)
			}
		}
		t.Logf("%s EXPLAIN (ANALYZE, FORMAT TEXT) executed fact_records scans=%v", tc.name, executedFactScans)

		wantPrefix := fmt.Sprintf("{vulnerability.advisory true}|{%d true}|", tc.wantCount)
		for _, variant := range []struct {
			label string
			sql   string
			args  []any
		}{
			{"legacy", ListReadinessQuery, baseArgs},
			{"current", listCurrentReadinessQuery, currArgs},
		} {
			rows := readinessResultRows(t, ctx, db, variant.sql, variant.args...)
			found := false
			for _, row := range rows {
				if strings.HasPrefix(row, wantPrefix) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s (%s): expected vulnerability.advisory count %d, rows=%v", tc.name, variant.label, tc.wantCount, rows)
			}
		}
	}
}

func explainTextWithArgs(t *testing.T, ctx context.Context, conn *sql.Conn, query string, args ...any) string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN text query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN text line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("EXPLAIN text rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

func assertScanOnlyImageRefNoIdentityReadiness(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	store PostgresReadinessStore,
	imageRef string,
) {
	t.Helper()
	var supportCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM container_image_identity_current_supports`).Scan(&supportCount); err != nil {
		t.Fatalf("count container_image_identity_current_supports: %v", err)
	}
	if supportCount != 0 {
		t.Fatalf("container_image_identity_current_supports count = %d, want 0", supportCount)
	}
	refSnap, err := store.ReadSupplyChainImpactReadiness(ctx, ReadinessQuery{ImageRef: imageRef})
	if err != nil {
		t.Fatalf("ReadSupplyChainImpactReadiness(scan-only image_ref): %v", err)
	}
	refCounts := evidenceFamilyCounts(refSnap)
	if refCounts[packet.EvidenceFamilyScannerWorkerAnalysis] != 1 {
		t.Fatalf("image_ref scanner_worker.analysis = %d, want 1", refCounts[packet.EvidenceFamilyScannerWorkerAnalysis])
	}
	if refCounts[packet.EvidenceFamilyVulnerabilityOSPackage] != 2 {
		t.Fatalf("image_ref vulnerability.os_package = %d, want 2", refCounts[packet.EvidenceFamilyVulnerabilityOSPackage])
	}
	refEnvelope := packet.BuildReadiness(packet.TargetScope{ImageRef: imageRef}, nil, false, refSnap)
	if refCounts[packet.EvidenceFamilyVulnerabilityAdvisory] != 2 {
		t.Fatalf("image_ref vulnerability.advisory = %d, want 2 (binary curl + source_package openssl without identity supports; missing_evidence=%v state=%q)",
			refCounts[packet.EvidenceFamilyVulnerabilityAdvisory], refEnvelope.MissingEvidence, refEnvelope.State)
	}
	var sawRefDerivedFresh bool
	for _, state := range refSnap.SourceStates {
		if state.Source == "osv" && state.ScopeID == "derived://osv/debian" && state.FreshnessState == "fresh" {
			sawRefDerivedFresh = true
		}
	}
	if !sawRefDerivedFresh {
		t.Fatalf("image_ref-only source_states = %#v, want fresh derived://osv/debian state", refSnap.SourceStates)
	}
	if refEnvelope.State != packet.ReadinessStateReadyZeroFindings {
		t.Fatalf("image_ref readiness state = %q, want %q (missing=%v reasons=%v)", refEnvelope.State, packet.ReadinessStateReadyZeroFindings, refEnvelope.MissingEvidence, refEnvelope.IncompleteReasons)
	}
	if packet.ReadinessMissingContains(refEnvelope.MissingEvidence, packet.MissingEvidenceAdvisorySources) {
		t.Fatalf("image_ref missing_evidence = %#v, must not contain advisory_sources", refEnvelope.MissingEvidence)
	}
	if len(refEnvelope.MissingEvidence) != 0 {
		t.Fatalf("image_ref missing_evidence = %#v, want empty", refEnvelope.MissingEvidence)
	}
}
