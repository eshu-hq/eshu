// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill_test

import (
	"fmt"
	"testing"
	"time"
)

func TestFactRecordsPartitionCutoverParityLive(t *testing.T) {
	ctxA, dbA, schemaA := openCutoverLiveDB(t, "part_cut_a", applyCutoverFullBootstrap)
	ctxB, dbB, schemaB := openCutoverLiveDB(t, "part_cut_b", applyPartitionBackfillBootstrapPreCutover)
	ctxRef, dbRef, schemaRef := openCutoverLiveDB(t, "part_cut_ref", applyPartitionBackfillBootstrapPreCutover)
	live := loadLiveSecondaryIndexes(t, ctxRef, dbRef)
	t.Logf("reference heap carries %d secondary indexes", len(live))

	seedPartitionShadowScopeGen(t, ctxB, dbB, "scope-cutover", "gen-cutover")
	for _, family := range partitionShadowFamilies {
		for i := 0; i < 5; i++ {
			insertPartitionShadowFactRow(t, ctxB, dbB, "scope-cutover", "gen-cutover",
				fmt.Sprintf("cut-%s-%02d", family, i), partitionShadowSeedKinds[family], "")
		}
	}
	seedCutoverViewRow(t, ctxB, dbB, "scope-cutover-view", "gen-cutover-view", "cut-view-00")
	role := fmt.Sprintf("eshu_zz_cutover_%d", time.Now().UnixNano())
	if _, err := dbB.ExecContext(ctxB, `CREATE ROLE `+quoteLiveIdent(role)+` NOLOGIN`); err != nil {
		t.Fatalf("create proof role: %v", err)
	}
	t.Cleanup(func() {
		dropCutoverProofRole(t, dbA, schemaA, dbB, schemaB, role)
	})
	grantCutoverProofRole(t, ctxB, dbB, schemaB, role)
	before := cutoverRowFingerprint(t, ctxB, dbB)
	runCutoverBackfillToReady(t, ctxB, dbB)
	if err := applyCutoverMigrationAlone(ctxB, dbB); err != nil {
		t.Fatalf("apply 522 on populated ready schema: %v", err)
	}
	assertCutoverRelkind(t, ctxB, dbB, "p")
	if after := cutoverRowFingerprint(t, ctxB, dbB); after != before {
		t.Fatalf("row fingerprint changed across cutover:\nbefore: %s\nafter:  %s", before, after)
	}
	grantCutoverProofRole(t, ctxA, dbA, schemaA, role)

	pinCutoverCatalogCounts(t, ctxA, dbA)
	pinCutoverCatalogCounts(t, ctxB, dbB)
	assertCutoverSnapshotsEqual(t,
		cutoverCatalogSnapshot(t, ctxA, dbA, schemaA),
		cutoverCatalogSnapshot(t, ctxB, dbB, schemaB))
	verifyRoutedIndexCoverage(t, ctxA, dbA, schemaA, "fact_records", "fact_records_", live, schemaRef, -1)
	verifyRoutedIndexCoverage(t, ctxB, dbB, schemaB, "fact_records", "fact_records_", live, schemaRef, -1)

	if got := queryPartitionInt(t, ctxB, dbB, `SELECT COUNT(*) FROM container_image_identity_current_supports WHERE scope_id = 'scope-cutover-view'`); got != 1 {
		t.Fatalf("rebound view returns %d rows on populated cutover, want 1", got)
	}
	if got := queryPartitionInt(t, ctxA, dbA, `SELECT COUNT(*) FROM container_image_identity_current_supports`); got != 0 {
		t.Fatalf("rebound view returns %d rows on fresh cutover, want 0", got)
	}
	seedPartitionShadowScopeGen(t, ctxA, dbA, "scope-cutover", "gen-cutover")
	probeCutoverProofRole(t, ctxA, dbA, role, "lp-cutover-a-00")
	probeCutoverProofRole(t, ctxB, dbB, role, "lp-cutover-b-00")

	authorizeCount := `SELECT COUNT(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'eshu_security' AND p.proname = 'authorize_static_impact_public_v1'`
	presentA := queryPartitionInt(t, ctxA, dbA, authorizeCount)
	presentB := queryPartitionInt(t, ctxB, dbB, authorizeCount)
	if presentA != presentB {
		t.Fatalf("authorize presence diverges: fresh=%d populated=%d", presentA, presentB)
	}
	if presentA == 0 {
		t.Logf("authorize_static_impact_public_v1 absent on isolated schemas; public-branch proof covers it")
		return
	}
	authorizeCall := `SELECT eshu_security.authorize_static_impact_public_v1('scope-cutover', 'gen-cutover', 0, '[]'::jsonb, 0, '00000000-0000-0000-0000-000000000000')`
	_, errA := dbA.ExecContext(ctxA, authorizeCall)
	_, errB := dbB.ExecContext(ctxB, authorizeCall)
	if (errA == nil) != (errB == nil) || (errA != nil && errA.Error() != errB.Error()) {
		t.Fatalf("authorize diverges: fresh=%v populated=%v", errA, errB)
	}
	t.Logf("authorize_static_impact_public_v1 behaves identically: err=%v", errA)
}
