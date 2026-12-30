// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9299 disposable PostgreSQL proof that a complete protected static impact write commits its finding fact and authority revision instead of dead-lettering on the missing publication transaction
//eshu:readiness:env ESHU_POSTGRES_DSN ESHU_POSTGRES_DISPOSABLE

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// TestSupplyChainImpactProtectedStaticPublishLive drives the production
// writer path end to end as a contracted runtime-writer: a complete
// protected static write must commit its finding fact and its authority
// revision row. Before the publisher exists this fails with "protected scan
// impact publication transaction is required" (the golden-corpus drain
// dead-letter behind the same error); after, the write commits and the
// revision pins the fence, payload hash, role revision, and identity.
func TestSupplyChainImpactProtectedStaticPublishLive(t *testing.T) {
	proof := openProtectedPublishProof(t)
	ctx, admin, worker := proof.ctx, proof.admin, proof.worker
	policyRevision, databaseIdentity := proof.policyRevision, proof.databaseIdentity

	const scopeID = "publish-proof-scope"
	const generationID = "publish-proof-gen"
	const factID = "publish-proof-fact"
	now := time.Now().UTC().Truncate(time.Second)
	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind,
		 partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1,'container_image','synthetic',$1,'synthetic',$1,$2,$2,'active','{}'::jsonb)`,
		scopeID, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at,
		 status, activated_at, payload)
		VALUES ($1,$2,'synthetic',$3,$3,'active',$3,'{}'::jsonb)`,
		generationID, scopeID, now)
	mustExecProofRow(t, ctx, admin,
		`UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`,
		generationID, scopeID)
	write := supplychaincore.SupplyChainImpactWrite{
		FencingToken: 7,
		IntentID:     "intent-publish-proof",
		ScopeID:      scopeID,
		GenerationID: generationID,
		SourceSystem: "vulnerability_intelligence",
		Findings: []supplychaincore.SupplyChainImpactFinding{
			{
				CVEID:           "CVE-2026-9299-1",
				PackageID:       "pkg:npm/publish-proof",
				Status:          supplychaincore.SupplyChainImpactAffectedExact,
				RepositoryID:    "repo://publish-proof/api",
				EvidenceFactIDs: []string{factID},
			},
		},
		StaticNonAdvisoryEvidenceFactIDs: []string{factID},
		ProtectedCompleteSet:             true,
	}
	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: worker}},
	}
	result, err := writer.WriteSupplyChainImpactFindings(ctx, write)
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v, want nil", err)
	}
	if result.FactsWritten != 1 {
		t.Fatalf("FactsWritten = %d, want 1", result.FactsWritten)
	}
	var revisionCount int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_static_impact_finding_authority_revisions
		WHERE impact_scope_id=$1 AND impact_generation_id=$2 AND impact_fencing_token=7
		  AND advisory_dependency_count=0 AND pinned_role_policy_revision=$3
		  AND pinned_database_identity=$4`,
		scopeID, generationID, policyRevision, databaseIdentity).Scan(&revisionCount); err != nil {
		t.Fatal(err)
	}
	if revisionCount != 1 {
		t.Fatalf("authority revisions = %d, want exactly one pinned static revision", revisionCount)
	}
	// The writer keeps a finding only in the supports table since #10880 PR-C2:
	// the support exists and no finding fact was written (the reject trigger is armed).
	var supportCount, factCount int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_finding_supports
		WHERE scope_id=$1 AND generation_id=$2`, scopeID, generationID).Scan(&supportCount); err != nil {
		t.Fatal(err)
	}
	if supportCount != 1 {
		t.Fatalf("supports = %d, want the one committed finding", supportCount)
	}
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM fact_records
		WHERE scope_id=$1 AND generation_id=$2 AND fact_kind='reducer_supply_chain_impact_finding'`, scopeID, generationID).Scan(&factCount); err != nil {
		t.Fatal(err)
	}
	if factCount != 0 {
		t.Fatalf("finding facts = %d, want 0: the writer no longer writes them", factCount)
	}

	// A byte-identical retry at the same fence replays as a no-op instead
	// of conflicting: the write commits and the revision count is unchanged.
	replay, err := writer.WriteSupplyChainImpactFindings(ctx, write)
	if err != nil {
		t.Fatalf("identical retry WriteSupplyChainImpactFindings() error = %v, want nil", err)
	}
	if replay.FactsWritten != 1 {
		t.Fatalf("identical retry FactsWritten = %d, want 1", replay.FactsWritten)
	}
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_static_impact_finding_authority_revisions
		WHERE impact_scope_id=$1 AND impact_generation_id=$2 AND impact_fencing_token=7`,
		scopeID, generationID).Scan(&revisionCount); err != nil {
		t.Fatal(err)
	}
	if revisionCount != 1 {
		t.Fatalf("authority revisions after retry = %d, want exactly one", revisionCount)
	}

	// A revoked writer authority fail-closes the next pass: with the
	// worker contract disabled, authorization refuses before any fact write.
	mustExecProofRow(t, ctx, admin, `UPDATE eshu_security.role_contracts SET enabled=FALSE`)
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, write); err == nil {
		t.Fatal("WriteSupplyChainImpactFindings() after contract revoke = nil, want the authority refusal")
	} else if !strings.Contains(err.Error(), "principal denied") {
		t.Fatalf("WriteSupplyChainImpactFindings() after contract revoke = %v, want the principal refusal", err)
	}
}

func mustExecProofRow(t *testing.T, ctx context.Context, admin *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := admin.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}

// TestSupplyChainImpactProtectedPublishCapturesWinnersDirtyKeysLive is the
// seeded-violation pair for the scanner triggers on the real publish path
// (#9805, #10837 direction C). The protected publication function inserts
// classification and association rows as its owner, from the runtime-writer's
// transaction. Under the staging queue every mark stages its own row, so the
// discriminant is the staged row count by source: with the insert triggers
// disabled only the writer's own marks land; with them enabled the scanner
// trigger's marks land too, which is the capture hole the audit exists to
// repair.
func TestSupplyChainImpactProtectedPublishCapturesWinnersDirtyKeysLive(t *testing.T) {
	if strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")) == "" {
		t.Skip("set ESHU_POSTGRES_DSN and ESHU_POSTGRES_DISPOSABLE=1 to run the scanner capture proof")
	}
	proof := openProtectedPublishProof(t)
	ctx, admin := proof.ctx, proof.admin

	writer := supplychaincore.PostgresSupplyChainImpactWriter{
		DB: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: proof.worker}},
	}
	now := time.Now().UTC().Truncate(time.Second)
	seedScope := func(scope, generation string) {
		mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind,
			 partition_key, observed_at, ingested_at, status, payload)
			VALUES ($1,'container_image','synthetic',$1,'synthetic',$1,$2,$2,'active','{}'::jsonb)`, scope, now)
		mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at,
			 status, activated_at, payload)
			VALUES ($1,$2,'synthetic',$3,$3,'active',$3,'{}'::jsonb)`, generation, scope, now)
		mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`, generation, scope)
	}
	publish := func(scope, generation, cve string) {
		t.Helper()
		const evidence = "scanner-capture-evidence"
		_, err := writer.WriteSupplyChainImpactFindings(ctx, supplychaincore.SupplyChainImpactWrite{
			FencingToken: 7, IntentID: "intent-" + scope, ScopeID: scope, GenerationID: generation,
			SourceSystem: "vulnerability_intelligence",
			Findings: []supplychaincore.SupplyChainImpactFinding{{
				CVEID: cve, PackageID: "pkg:npm/scanner-capture", Status: supplychaincore.SupplyChainImpactAffectedExact,
				RepositoryID: "repo://scanner-capture/api", EvidenceFactIDs: []string{evidence},
			}},
			StaticNonAdvisoryEvidenceFactIDs: []string{evidence},
			ProtectedCompleteSet:             true,
		})
		if err != nil {
			t.Fatalf("publish %s: %v", scope, err)
		}
	}
	stagedMarksOf := func(cve string) (writer, scanner int64) {
		t.Helper()
		if err := admin.QueryRowContext(ctx, `
SELECT count(*) FILTER (WHERE source IN ('fact_upsert', 'fact_retract')),
       count(*) FILTER (WHERE source = 'scanner')
FROM supply_chain_impact_winners_dirty_staging
WHERE kind = 'fact' AND package_id = 'pkg:npm/scanner-capture'
  AND repository_id = 'repo://scanner-capture/api' AND c0 = $1`, cve).Scan(&writer, &scanner); err != nil {
			t.Fatalf("read staged marks for %s: %v", cve, err)
		}
		return writer, scanner
	}

	// Violation: the insert triggers are disabled, so only the writer's own
	// marks stage and no scanner mark lands.
	mustExecProofRow(t, ctx, admin, `ALTER TABLE scanner_image_result_fact_classifications DISABLE TRIGGER scanner_classifications_winners_dirty_insert`)
	mustExecProofRow(t, ctx, admin, `ALTER TABLE scanner_image_result_fact_associations DISABLE TRIGGER scanner_associations_winners_dirty_insert`)
	seedScope("scanner-capture-red", "scanner-capture-red/g1")
	publish("scanner-capture-red", "scanner-capture-red/g1", "CVE-2026-9805-1")
	if writer, scanner := stagedMarksOf("CVE-2026-9805-1"); writer < 1 || scanner != 0 {
		t.Fatalf("with the scanner triggers disabled the publish staged writer=%d scanner=%d, want writer>=1 scanner=0 (writer marks only)", writer, scanner)
	}

	// Shipped triggers: the same publish stages the writer's marks plus the
	// scanner trigger's marks of the same key.
	mustExecProofRow(t, ctx, admin, `ALTER TABLE scanner_image_result_fact_classifications ENABLE TRIGGER scanner_classifications_winners_dirty_insert`)
	mustExecProofRow(t, ctx, admin, `ALTER TABLE scanner_image_result_fact_associations ENABLE TRIGGER scanner_associations_winners_dirty_insert`)
	seedScope("scanner-capture-green", "scanner-capture-green/g1")
	publish("scanner-capture-green", "scanner-capture-green/g1", "CVE-2026-9805-2")
	if writer, scanner := stagedMarksOf("CVE-2026-9805-2"); writer < 1 || scanner < 1 {
		t.Fatalf("with the scanner triggers enabled the publish staged writer=%d scanner=%d, want writer>=1 scanner>=1 (writer marks plus scanner marks)", writer, scanner)
	}
}
