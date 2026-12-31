// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type foldStatsLoader interface {
	ListActiveSupplyChainImpactFactsWithStats(context.Context, supplychaincore.SupplyChainImpactFactFilter) ([]facts.Envelope, supplychaincore.SupplyChainImpactActiveEvidenceLoadStats, error)
}

// TestAuthorizedLoaderEngagedFoldPublishesFoldedEvidenceLive pins the engaged
// half of the #9855 fix. It drives the real engaged branch of the authorized
// loader (role policy installed, repeatable-read snapshot, advisory and target
// authority reads), folds JS/TS files through the real snapshot FactStore SQL,
// then publishes through the real protected writer as a contracted
// runtime-writer. The disengaged loop's list is discarded by the handler, so
// only this test fails when the engaged loop lists the digest's synthetic ID.
func engagedProofAdminEnv() (adminDSN, optIn string) {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		return dsn, os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")),
		os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DISPOSABLE")
}

func openEngagedProofClone(t *testing.T) (context.Context, *sql.DB, string) {
	t.Helper()
	adminDSN, optIn := engagedProofAdminEnv()
	if adminDSN == "" {
		t.Skip("needs ESHU_POSTGRES_DSN or ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN")
	}
	// The scheduled-bulk DSN names the job's working database; the
	// disposable helpers require the administrative "postgres" database,
	// so derive it the way openProtectedPublishProof does.
	adminDSN = postgresproof.DisposableAdminDSN(t, adminDSN)
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, admin := postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
	return ctx, admin, adminDSN
}

func TestAuthorizedLoaderEngagedFoldPublishesFoldedEvidenceLive(t *testing.T) {
	ctx, admin, adminDSN := openEngagedProofClone(t)

	const roleName = "fold_engaged_worker"
	const rolePassword = "local-proof-only"
	mustExecProofRow(t, ctx, admin, `DROP ROLE IF EXISTS "`+roleName+`"`)
	mustExecProofRow(t, ctx, admin, `CREATE ROLE "`+roleName+`" LOGIN PASSWORD '`+rolePassword+`'`)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP OWNED BY "`+roleName+`"; DROP ROLE IF EXISTS "`+roleName+`"`)
	})
	var roleOID int64
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname=$1`, roleName).Scan(&roleOID); err != nil {
		t.Fatal(err)
	}
	const policyRevision = 985501
	mustExecProofRow(t, ctx, admin, `INSERT INTO eshu_security.role_policy_state
		(policy_revision, database_oid, database_identity, system_identifier,
		 inventory_version, owner_role_oid, authority_epoch, active)
		SELECT $1, (SELECT oid FROM pg_database WHERE datname=current_database()), '11111111-2222-4333-8444-555555555555',
		 (SELECT system_identifier FROM pg_control_system()), 1,
		 (SELECT oid FROM pg_roles WHERE rolname=current_user), 1, TRUE`, policyRevision)
	mustExecProofRow(t, ctx, admin, `INSERT INTO eshu_security.role_contracts
		(contract_id, policy_revision, workload_class, connection_route, profile,
		 session_role_oid, effective_role_oid, enabled)
		VALUES ('fold-engaged-writer',$1,'scanner-worker','writer','runtime-writer',$2,$2,TRUE)`, policyRevision, roleOID)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_desired_policy (desired_revision, desired_sha256) VALUES (1,$1)`, strings.Repeat("0", 64))
	var dbName string
	if err := admin.QueryRowContext(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		t.Fatal(err)
	}
	grantInventoryRequired(t, ctx, admin, roleName, "runtime-writer")
	grantImpactWriterPregrants(t, ctx, admin, dbName, roleName)

	const scopeID, generationID, repoID = "fold-engaged-scope", "fold-engaged-gen", "repo://fold-engaged/web"
	now := time.Now().UTC().Truncate(time.Second)
	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1,'vulnerability_intelligence','synthetic',$1,'synthetic',$1,$2,$2,'active','{}'::jsonb)`, scopeID, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
		status, activated_at, payload) VALUES ($1,$2,'synthetic',$3,$3,'active',$3,'{}'::jsonb)`, generationID, scopeID, now)
	mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`, generationID, scopeID)
	seed := func(id, kind, payload string, tomb bool) {
		mustExecProofRow(t, ctx, admin, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, fencing_token)
			VALUES ($1,$2,$3,$4,fact_domain_family($4),$1,'synthetic',$1,$5,$5,$6,$7::jsonb,0)`, id, scopeID, generationID, kind, now, tomb, payload)
	}
	jsFile := `{"repo_id":"` + repoID + `","language":"typescript","parsed_file_data":{"language":"typescript","lang":"typescript","imports":[{"name":"left-pad","source":"left-pad"}]}}`
	// Byte order deliberately differs from insert order; 'Z' < 'a'.
	seed("file:b-ts", "file", jsFile, false)
	seed("file:Z-ts", "file", jsFile, false)
	seed("file:a-ts", "file", jsFile, false)
	seed("file:tomb-ts", "file", jsFile, true)
	seed("file:py", "file", `{"repo_id":"`+repoID+`","language":"python","parsed_file_data":{"language":"python"}}`, false)

	var foldedFiles int
	var leakedFiles []string
	loader := supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(postgres.SQLDB{DB: admin}, factstore.AuthorizedImpactFactStoreSeams())
	loaded, err := loader.ListAuthorizedSupplyChainImpactEvidence(ctx,
		reducercontract.Intent{ScopeID: scopeID, GenerationID: generationID, Domain: reducercontract.DomainSupplyChainImpact},
		func(ctx context.Context, fl factload.FactLoader, public []facts.Envelope) (supplychaincore.AuthorizedStaticSupplyChainImpactLoad, error) {
			if public == nil {
				t.Fatal("static expansion got nil public advisories: the loader took the DISENGAGED branch")
			}
			sl, ok := fl.(foldStatsLoader)
			if !ok {
				t.Fatalf("snapshot loader %T has no stats method", fl)
			}
			fold := supplychaincore.NewFileReachabilityFold(nil)
			envs, stats, err := sl.ListActiveSupplyChainImpactFactsWithStats(ctx, supplychaincore.SupplyChainImpactFactFilter{
				FileRepositoryIDs: []string{repoID}, FileFold: fold,
			})
			if err != nil {
				return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{}, err
			}
			foldedFiles = stats.FoldedFiles
			for _, e := range envs {
				if e.FactKind == "file" {
					leakedFiles = append(leakedFiles, e.FactID)
				}
			}
			digest, ok := fold.DigestEnvelope()
			if !ok {
				t.Fatal("no digest")
			}
			out := append(envs, facts.Envelope{FactID: "fold-engaged-scope-fact", FactKind: "package_registry.package", ScopeID: scopeID}, digest)
			return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{Envelopes: out, SuppressionEnvelopes: out, Complete: true}, nil
		})
	if err != nil {
		t.Fatalf("engaged load: %v", err)
	}
	t.Logf("engaged=%v complete=%v reason=%q folded=%d leaked=%v ids=%v", loaded.ProtectionEngaged, loaded.Complete, loaded.CoverageReason, foldedFiles, leakedFiles, loaded.StaticNonAdvisoryEvidenceFactIDs)
	if !loaded.ProtectionEngaged || !loaded.Complete {
		t.Fatalf("want engaged+complete, got engaged=%v complete=%v reason=%q", loaded.ProtectionEngaged, loaded.Complete, loaded.CoverageReason)
	}
	if foldedFiles != 3 || len(leakedFiles) != 0 {
		t.Fatalf("fold: folded=%d leaked=%v, want 3 folded (tombstone filtered by SQL, python by language), none returned", foldedFiles, leakedFiles)
	}
	want := []string{"fold-engaged-scope-fact", "file:Z-ts", "file:a-ts", "file:b-ts"}
	if !slices.Equal(loaded.StaticNonAdvisoryEvidenceFactIDs, want) {
		t.Fatalf("StaticNonAdvisoryEvidenceFactIDs = %v, want %v (byte-sorted folded IDs, digest ID excluded)", loaded.StaticNonAdvisoryEvidenceFactIDs, want)
	}

	workerDSN, err := proofWorkerDSN(adminDSN, dbName, roleName, rolePassword)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := sql.Open("pgx", workerDSN)
	if err != nil {
		t.Fatal(err)
	}
	worker.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = worker.Close() })
	writer := supplychaincore.PostgresSupplyChainImpactWriter{DB: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: worker}}}
	mk := func(token int64, ids []string, evidence ...string) supplychaincore.SupplyChainImpactWrite {
		return supplychaincore.SupplyChainImpactWrite{
			FencingToken: token, IntentID: "fold-engaged-intent", ScopeID: scopeID, GenerationID: generationID,
			SourceSystem: "vulnerability_intelligence",
			Findings: []supplychaincore.SupplyChainImpactFinding{{
				CVEID: "CVE-2026-98550", PackageID: "pkg:npm/left-pad", Status: supplychaincore.SupplyChainImpactAffectedExact,
				RepositoryID: repoID, EvidenceFactIDs: evidence,
			}},
			StaticNonAdvisoryEvidenceFactIDs: ids,
			ProtectedCompleteSet:             true,
		}
	}
	// 1. Old-style list (envelope FactIDs incl. synthetic digest ID) rejects the folded reachability evidence.
	oldStyle := []string{"fold-engaged-scope-fact", supplychaincore.FileReachabilityDigestFactKind}
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, mk(5, oldStyle, "file:a-ts", "fold-engaged-scope-fact")); err == nil || !strings.Contains(err.Error(), "unclassified evidence") {
		t.Fatalf("old-style list write err = %v, want unclassified evidence (control: the test discriminates F1)", err)
	} else {
		t.Logf("control (pre-fix list) refused: %v", err)
	}
	// 2. An unknown evidence ID is still refused with the expanded list.
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, mk(6, loaded.StaticNonAdvisoryEvidenceFactIDs, "file:unknown", "file:a-ts")); err == nil || !strings.Contains(err.Error(), "unclassified evidence") {
		t.Fatalf("unknown-ID write err = %v, want unclassified evidence", err)
	} else {
		t.Logf("unknown ID refused: %v", err)
	}
	// 2b. The synthetic digest ID cited as evidence is refused (it is not listed).
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, mk(7, loaded.StaticNonAdvisoryEvidenceFactIDs, supplychaincore.FileReachabilityDigestFactKind)); err == nil || !strings.Contains(err.Error(), "unclassified evidence") {
		t.Fatalf("digest-ID write err = %v, want unclassified evidence", err)
	}
	// 2c. A tombstoned file ID that the fold never saw (SQL filters tombstones) is refused.
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, mk(8, loaded.StaticNonAdvisoryEvidenceFactIDs, "file:tomb-ts")); err == nil || !strings.Contains(err.Error(), "unclassified evidence") {
		t.Fatalf("tombstone-ID write err = %v, want unclassified evidence", err)
	}
	// 3. The fixed list publishes the folded reachability evidence.
	result, err := writer.WriteSupplyChainImpactFindings(ctx, mk(9, loaded.StaticNonAdvisoryEvidenceFactIDs, "file:Z-ts", "file:a-ts", "fold-engaged-scope-fact"))
	if err != nil {
		t.Fatalf("fixed-list protected write: %v", err)
	}
	var revisions int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM scanner_static_impact_finding_authority_revisions
		WHERE impact_scope_id=$1 AND impact_generation_id=$2 AND impact_fencing_token=9`, scopeID, generationID).Scan(&revisions); err != nil {
		t.Fatal(err)
	}
	t.Logf("fixed list: FactsWritten=%d revisions=%d", result.FactsWritten, revisions)
	if result.FactsWritten != 1 || revisions != 1 {
		t.Fatalf("FactsWritten=%d revisions=%d, want 1/1", result.FactsWritten, revisions)
	}
}

// engagedLoaderProof opens a disposable PostgreSQL clone with the role policy
// installed (protection engaged) and returns its admin handle.
func engagedLoaderProof(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	ctx, admin, _ := openEngagedProofClone(t)

	const roleName = "go_warning_engaged_worker"
	mustExecProofRow(t, ctx, admin, `DROP ROLE IF EXISTS "`+roleName+`"`)
	mustExecProofRow(t, ctx, admin, `CREATE ROLE "`+roleName+`" LOGIN PASSWORD 'local-proof-only'`)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), `DROP OWNED BY "`+roleName+`"; DROP ROLE IF EXISTS "`+roleName+`"`)
	})
	var roleOID int64
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname=$1`, roleName).Scan(&roleOID); err != nil {
		t.Fatal(err)
	}
	const policyRevision = 1003001
	mustExecProofRow(t, ctx, admin, `INSERT INTO eshu_security.role_policy_state
		(policy_revision, database_oid, database_identity, system_identifier,
		 inventory_version, owner_role_oid, authority_epoch, active)
		SELECT $1, (SELECT oid FROM pg_database WHERE datname=current_database()), '11111111-2222-4333-8444-555555555555',
		 (SELECT system_identifier FROM pg_control_system()), 1,
		 (SELECT oid FROM pg_roles WHERE rolname=current_user), 1, TRUE`, policyRevision)
	mustExecProofRow(t, ctx, admin, `INSERT INTO eshu_security.role_contracts
		(contract_id, policy_revision, workload_class, connection_route, profile,
		 session_role_oid, effective_role_oid, enabled)
		VALUES ('go-warning-engaged-writer',$1,'scanner-worker','writer','runtime-writer',$2,$2,TRUE)`, policyRevision, roleOID)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_desired_policy (desired_revision, desired_sha256) VALUES (1,$1)`, strings.Repeat("0", 64))
	return ctx, admin
}

// loadEngagedWithStaticFacts runs the engaged authorized loader for one impact
// scope with a static expansion that returns exactly envelopes.
func loadEngagedWithStaticFacts(t *testing.T, ctx context.Context, admin *sql.DB, envelopes []facts.Envelope) supplychaincore.AuthorizedSupplyChainImpactLoad {
	t.Helper()

	now := time.Now().UTC().Truncate(time.Second)
	const scopeID, generationID = "vulnerability_intelligence:orders-api:go-alias", "go-warning-engaged-gen"
	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1,'vulnerability_intelligence','synthetic',$1,'synthetic',$1,$2,$2,'active','{}'::jsonb)`, scopeID, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
		status, activated_at, payload) VALUES ($1,$2,'synthetic',$3,$3,'active',$3,'{}'::jsonb)`, generationID, scopeID, now)
	mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`, generationID, scopeID)

	loader := supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(postgres.SQLDB{DB: admin}, factstore.AuthorizedImpactFactStoreSeams())
	loaded, err := loader.ListAuthorizedSupplyChainImpactEvidence(ctx,
		reducercontract.Intent{ScopeID: scopeID, GenerationID: generationID, Domain: reducercontract.DomainSupplyChainImpact},
		func(_ context.Context, _ factload.FactLoader, public []facts.Envelope) (supplychaincore.AuthorizedStaticSupplyChainImpactLoad, error) {
			if public == nil {
				t.Fatal("static expansion got nil public advisories: the loader took the DISENGAGED branch")
			}
			return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{Envelopes: envelopes, SuppressionEnvelopes: envelopes, Complete: true}, nil
		})
	if err != nil {
		t.Fatalf("engaged load: %v", err)
	}
	return loaded
}

// TestAuthorizedLoaderEngagedKeepsAGoReachabilityWarningStaticLive proves, on an
// engaged store, that the unfinished-scan warning the cross-scope Go stage loads
// from a go-reachability scope does not fail the pass closed: it passes as static
// non-advisory evidence beside the module evidence of the same scan, so the
// finding can read analysis_failed. Expected on main before the screen change
// (#10030): CoverageReason "policy_unavailable", because the warning kind is
// target-only by kind collision with the image analyzers.
func TestAuthorizedLoaderEngagedKeepsAGoReachabilityWarningStaticLive(t *testing.T) {
	ctx, admin := engagedLoaderProof(t)
	const goScope = "go-reachability://repository:r_ea78e8bb"
	envelopes := []facts.Envelope{
		{
			FactID: "go-module-evidence", ScopeID: goScope, FactKind: "vulnerability.go_module_evidence",
			Payload: map[string]any{"repository_id": "repository:r_ea78e8bb", "relative_path": "legacy/go.mod", "module_path": "github.com/acme/legacy-lib"},
		},
		{
			FactID: "go-toolchain-warning", ScopeID: goScope, FactKind: facts.ScannerWorkerWarningFactKind,
			Payload: map[string]any{
				"analyzer": "go_reachability", "analysis_status": "not_scanned", "reason": "toolchain_unsupported",
				"repository_id": "repository:r_ea78e8bb", "relative_path": "legacy/go.mod",
				"target_kind": "repository", "target_locator_hash": "sha256:510d18e9994bab03f03457cb59d2cc94b0bb2084d1ae8f8aedb69b6425b5b776",
				"warning_class": "scanner_worker_warning", "coverage_status": "unsupported",
			},
		},
	}
	loaded := loadEngagedWithStaticFacts(t, ctx, admin, envelopes)
	t.Logf("engaged=%v complete=%v reason=%q ids=%v", loaded.ProtectionEngaged, loaded.Complete, loaded.CoverageReason, loaded.StaticNonAdvisoryEvidenceFactIDs)
	if !loaded.ProtectionEngaged {
		t.Fatalf("want an engaged load, got engaged=%v", loaded.ProtectionEngaged)
	}
	if loaded.CoverageReason != "" || !loaded.Complete {
		t.Fatalf("complete=%v reason=%q, want a complete load: a go_reachability warning in a go-reachability scope is static Go evidence", loaded.Complete, loaded.CoverageReason)
	}
	for _, id := range []string{"go-module-evidence", "go-toolchain-warning"} {
		if !slices.Contains(loaded.StaticNonAdvisoryEvidenceFactIDs, id) {
			t.Fatalf("StaticNonAdvisoryEvidenceFactIDs = %v, want %s listed", loaded.StaticNonAdvisoryEvidenceFactIDs, id)
		}
	}
}

// TestAuthorizedLoaderEngagedRefusesAnImageAnalyzerWarningWithoutReceiptLive is
// the twin: an image-analyzer warning on the static path with no scan receipt
// still fails the pass closed with policy_unavailable. Expected on main and after
// the screen change.
func TestAuthorizedLoaderEngagedRefusesAnImageAnalyzerWarningWithoutReceiptLive(t *testing.T) {
	ctx, admin := engagedLoaderProof(t)
	envelopes := []facts.Envelope{
		{
			FactID: "image-warning", ScopeID: "scanner-worker://repository/repo-123", FactKind: facts.ScannerWorkerWarningFactKind,
			Payload: map[string]any{"analyzer": "trivy", "analysis_status": "not_scanned", "reason": "scan_failed"},
		},
	}
	loaded := loadEngagedWithStaticFacts(t, ctx, admin, envelopes)
	t.Logf("engaged=%v complete=%v reason=%q", loaded.ProtectionEngaged, loaded.Complete, loaded.CoverageReason)
	if loaded.Complete || loaded.CoverageReason != "policy_unavailable" {
		t.Fatalf("complete=%v reason=%q, want an incomplete load with policy_unavailable for a receipt-less image-analyzer warning", loaded.Complete, loaded.CoverageReason)
	}
}

// seedActiveScope inserts one scope with an active generation.
func seedActiveScope(t *testing.T, ctx context.Context, admin *sql.DB, scopeID, generationID, scopeKind, system string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1,$2,$3,$1,$3,$1,$4,$4,'active','{}'::jsonb)`, scopeID, scopeKind, system, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
		status, activated_at, payload) VALUES ($1,$2,'synthetic',$3,$3,'active',$3,'{}'::jsonb)`, generationID, scopeID, now)
	mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`, generationID, scopeID)
}

// seedActiveFact inserts one live fact into an active scope generation.
func seedActiveFact(t *testing.T, ctx context.Context, admin *sql.DB, scopeID, generationID, factID, kind, payload string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	mustExecProofRow(t, ctx, admin, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
		source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, fencing_token)
		VALUES ($1,$2,$3,$4,fact_domain_family($4),$1,'synthetic',$1,$5,$5,FALSE,$6::jsonb,0)`, factID, scopeID, generationID, kind, now, payload)
}

// captureOnlyImpactWriter records the write the handler hands it. The test
// needs the handler's verdict, not the protected publication machinery.
type captureOnlyImpactWriter struct {
	write supplychaincore.SupplyChainImpactWrite
	calls int
}

func (w *captureOnlyImpactWriter) WriteSupplyChainImpactFindings(
	_ context.Context, write supplychaincore.SupplyChainImpactWrite,
) (supplychaincore.SupplyChainImpactWriteResult, error) {
	w.calls++
	w.write = write
	return supplychaincore.SupplyChainImpactWriteResult{}, nil
}

// TestAuthorizedHandleEngagedLoadsAGoReachabilityWarningThroughTheGoStageLive
// runs the real handler over an ENGAGED store: the real authorized loader, the
// real static snapshot reads (protectedImpactStaticFactSQL), and the real
// cross-scope Go stage reading a go-reachability://repository:r_ea78e8bb scope
// that holds module evidence and an unfinished-scan warning. The pass must
// complete and the Go stage must return both Go facts. Expected on main before
// the screen change (#10030): Handle returns the authorized impact coverage
// incomplete error, because the warning trips policy_unavailable.
//
// The finding verdict (analysis_failed) is not asserted here: an engaged store
// builds findings only from registered public advisory authority (registrations,
// an active approved generation, a published receipt pinned to the role policy
// and database identity, and per-fact payload hashes), which this proof does not
// seed. The verdict for the same facts is pinned hermetically in
// TestGoScanFactsFromTheGoReachabilityScopeJoinThroughTheGoStage.
func TestAuthorizedHandleEngagedLoadsAGoReachabilityWarningThroughTheGoStageLive(t *testing.T) {
	ctx, admin := engagedLoaderProof(t)
	const (
		orders      = "vulnerability_intelligence:orders-api:go-alias"
		ordersGen   = "go-warning-handle-gen"
		goScope     = "go-reachability://repository:r_ea78e8bb"
		goGen       = "go-warning-handle-go-gen"
		repository  = "repository:r_ea78e8bb"
		modulePath  = "github.com/acme/legacy-lib"
		relativeMod = "legacy/go.mod"
	)
	seedActiveScope(t, ctx, admin, orders, ordersGen, "vulnerability_intelligence", "synthetic")
	seedActiveFact(t, ctx, admin, orders, ordersGen, "orders-consumption", "reducer_package_consumption_correlation",
		`{"package_id":"gomod://proxy.golang.org/`+modulePath+`","relationship_kind":"consumption","repository_id":"`+repository+`",
		  "dependency_range":"v0.1.0","canonical_writes":1,"evidence_fact_ids":["manifest-lock-1"]}`)
	seedActiveScope(t, ctx, admin, goScope, goGen, "scanner_worker", "scanner_worker")
	seedActiveFact(t, ctx, admin, goScope, goGen, "go-module-evidence", "vulnerability.go_module_evidence",
		`{"repository_id":"`+repository+`","module_path":"`+modulePath+`","relative_path":"`+relativeMod+`","required_version":"v0.1.0",
		  "root_go_version":"1.99","root_module_path":"github.com/acme/orders-legacy","source":"go_module_manifest","indirect":false,"line_number":5}`)
	seedActiveFact(t, ctx, admin, goScope, goGen, "go-toolchain-warning", "scanner_worker.warning",
		`{"analyzer":"go_reachability","analysis_status":"not_scanned","coverage_status":"unsupported","reason":"toolchain_unsupported",
		  "repository_id":"`+repository+`","relative_path":"`+relativeMod+`","target_kind":"repository","target_locator_hash":"sha256:510d18e9994bab03f03457cb59d2cc94b0bb2084d1ae8f8aedb69b6425b5b776","warning_class":"scanner_worker_warning"}`)

	writer := &captureOnlyImpactWriter{}
	handler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: admin}},
		FactLoader:                      factstore.NewFactStore(postgres.SQLDB{DB: admin}),
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(postgres.SQLDB{DB: admin}, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          writer,
	}
	result, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID: "intent:go-warning-engaged", ScopeID: orders, GenerationID: ordersGen,
		SourceSystem: "vulnerability_intelligence", Domain: reducercontract.DomainSupplyChainImpact,
		Cause: "synthetic #10030 engaged Go warning proof",
	})
	if err != nil {
		t.Fatalf("Handle() over an engaged store: %v (a go_reachability warning from a go-reachability scope must not fail the pass closed)", err)
	}
	if got := result.SubSignals["go_reachability_facts"]; got != 2 {
		t.Fatalf("go_reachability_facts = %v, want 2 (module evidence and the warning from the go-reachability scope)", got)
	}
	if writer.calls != 1 {
		t.Fatalf("writer calls = %d, want the pass to reach its write", writer.calls)
	}
}

// TestAuthorizedLoaderEngagedStage2B1AssetOwnedScopesLive proves on a real
// 452-migration PG18 bootstrap clone with eshu_security.role_policy_state active:
//   - A git-repository-scope: pass with 12+ unrelated registered public
//     advisories, 1 matching registered public advisory (OSV), and 1 hosted
//     scanner_image_targets (image://derived/...) row running at EvidenceBudget=8:
//     syncs asset_dependency_keys > 0, commits the exact matching finding,
//     keeps PartialEvidence=false (0 evidence_budget truncation), and leaks 0
//     image://derived/ findings or ScanPublications.
//   - A non-derived image: scope carrying raw unreceipted os_package/analysis
//     facts and 1 pre-seeded asset_dependency_keys row fails closed with
//     policy_unavailable without wiping asset_dependency_keys (remains 1), and
//     BackfillRunner also preserves authority boundaries cleanly.
func TestAuthorizedLoaderEngagedStage2B1AssetOwnedScopesLive(t *testing.T) {
	ctx, admin := engagedLoaderProof(t)
	now := time.Now().UTC().Truncate(time.Second)

	// Mark Stage 2B-1 index convergence markers ready so AssetOwnedEvaluationEnabled runs.
	sqldb := postgres.SQLDB{DB: admin}
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "engaged-stage2b1-proof"}
	idxStore := supplychainindex.NewStore(sqldb).WithManifestReader(fanOut)
	for _, marker := range []string{
		supplychainindex.MarkerVulnCatalogIndexV1,
		supplychainindex.MarkerAssetKeyIndexV1,
		supplychainindex.MarkerAssetOwnedEvalV1,
	} {
		if err := idxStore.MarkComplete(ctx, marker); err != nil {
			t.Fatalf("MarkComplete(%s): %v", marker, err)
		}
	}

	const (
		policyRev     = int64(1003001)
		dbIdentity    = "11111111-2222-4333-8444-555555555555"
		gitScope      = "git-repository-scope:repository:engaged-repo-1"
		gitGen        = "gen-engaged-git-1"
		repoID        = "repository:engaged-repo-1"
		imgScope      = "image:alpine:3.19"
		imgGen        = "gen-engaged-img-1"
		advInst       = "osv-engaged-inst"
		advScope      = "vuln-intel://osv/engaged-stage2b1"
		advGen        = "gen-engaged-adv-1"
		advRegID      = "reg-osv-engaged"
		derivedDigest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		derivedScope  = "image://derived/dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
		derivedGen    = "gen-derived-engaged-1"
		srcInst       = "k8s-engaged-src"
		scannerInst   = "scanner-engaged-hosted"
		srcScope      = "kubernetes_live:cluster-engaged:running"
		srcGen        = "gen-k8s-engaged-1"
	)

	seedActiveFactWithSystem := func(scopeID, generationID, factID, kind, collectorKind, sourceSystem string, fence int64, payload string) {
		t.Helper()
		mustExecProofRow(t, ctx, admin, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
			schema_version, collector_kind, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, fencing_token)
			VALUES ($1,$2,$3,$4,fact_domain_family($4),$1,'1.0.0',$5,$6,$1,$7,$7,FALSE,$8::jsonb,$9)`, factID, scopeID, generationID, kind, collectorKind, sourceSystem, now, payload, fence)
	}

	seedActiveScope(t, ctx, admin, gitScope, gitGen, "repository", "git")
	seedActiveFactWithSystem(gitScope, gitGen, "repo-engaged-1", "repository", "git", "git", 0,
		`{"repo_id":"`+repoID+`","name":"engaged-repo-1"}`)
	seedActiveFactWithSystem(gitScope, gitGen, "dep-engaged-1", factload.FactKindContentEntity, "git", "git", 0,
		`{"repo_id":"`+repoID+`","relative_path":"package-lock.json","entity_type":"Variable","entity_name":"lodash","entity_metadata":{"config_kind":"dependency","package_manager":"npm","dependency_name":"lodash"}}`)

	// Non-derived image scope with raw os_package + scanner_worker.analysis (no receipt) + 1 pre-seeded key.
	seedActiveScope(t, ctx, admin, imgScope, imgGen, "image", "scanner_worker")
	seedActiveFactWithSystem(imgScope, imgGen, "os-engaged-1", "vulnerability.os_package", "os_package_vulnerability", "scanner_worker", 0,
		`{"distro":"alpine","distro_version":"3.19","package_manager":"apk","name":"openssl","arch":"x86_64","repository_class":"vendor","vendor_advisory_source":"alpine","installed_version_raw":"3.1.4-r1","purl":"pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19"}`)
	seedActiveFactWithSystem(imgScope, imgGen, "sw-analysis-engaged-1", facts.ScannerWorkerAnalysisFactKind, "scanner_worker", "scanner_worker", 0,
		`{"analyzer":"os_packages","target_kind":"container_image","target_locator_hash":"sha256:4444444444444444444444444444444444444444444444444444444444444444","analysis_status":"completed","coverage_status":"scanned","result_count":1,"fact_count":1,"image_reference":"alpine:3.19","image_digest":"sha256:4444444444444444444444444444444444444444444444444444444444444444","evidence_source":"filesystem","extraction_reason":"scanned"}`)
	if _, _, err := idxStore.SyncAssetKeys(ctx, imgScope, imgGen, []supplychaincore.AssetDependencyKey{{
		KeyKind: supplychaincore.CatalogAssetKeyKindOSLookup, Ecosystem: "alpine", LookupKey: "pkg:apk/alpine/openssl",
	}}, nil); err != nil {
		t.Fatalf("pre-seed image asset_dependency_keys: %v", err)
	}

	// 1. Seed REAL registered public OSV advisory authority (13 unrelated + 1 matching CVE for npm:lodash).
	mustExecProofRow(t, ctx, admin, `INSERT INTO collector_instances
		(instance_id, collector_kind, mode, enabled, claims_enabled, configuration, last_observed_at, created_at, updated_at)
		VALUES ($1, 'vulnerability_intelligence', 'continuous', TRUE, TRUE, '{}'::jsonb, $2, $2, $2)`, advInst, now)
	var advConfigSHA string
	var advCollectorEpoch int64
	if err := admin.QueryRowContext(ctx, `SELECT encode(sha256(convert_to(configuration::text, 'UTF8')), 'hex') FROM collector_instances WHERE instance_id = $1`, advInst).Scan(&advConfigSHA); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRowContext(ctx, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'collector_instance' AND authority_key = jsonb_build_array($1::text)::text`, advInst).Scan(&advCollectorEpoch); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, payload)
		VALUES ($1, 'vulnerability_intelligence', 'vulnerability_intelligence', $1, 'vulnerability_intelligence', $1, $2, $2, 'active', '{}'::jsonb)`, advScope, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`, advGen, advScope, now)
	mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, advGen, advScope)

	var advScopeEpoch int64
	if err := admin.QueryRowContext(ctx, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'advisory_scope' AND authority_key = jsonb_build_array($1::text)::text`, advScope).Scan(&advScopeEpoch); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_public_registrations
		(registration_id, collector_instance_id, advisory_scope_id, configuration_sha256, pinned_collector_instance_epoch,
		 trusted_source_class, provider_id, content_profile, allowed_fact_kinds, max_age_seconds, active)
		VALUES ($1, $2, $3, $4, $5, 'osv', 'osv', 'supply_chain_impact_v1', '["vulnerability.cve","vulnerability.affected_package"]'::jsonb, 3600, TRUE)`,
		advRegID, advInst, advScope, advConfigSHA, advCollectorEpoch)
	var advRegEpoch, advGrantEpoch, currentUserOID int64
	if err := admin.QueryRowContext(ctx, `SELECT authority_epoch FROM scanner_advisory_public_registrations WHERE registration_id = $1`, advRegID).Scan(&advRegEpoch); err != nil {
		t.Fatal(err)
	}
	if err := admin.QueryRowContext(ctx, `SELECT oid::bigint FROM pg_roles WHERE rolname = current_user`).Scan(&currentUserOID); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_producer_grants
		(principal_oid, collector_instance_id, advisory_scope_id, active) VALUES ($1, $2, $3, TRUE)`,
		currentUserOID, advInst, advScope)
	if err := admin.QueryRowContext(ctx, `SELECT grant_epoch FROM scanner_advisory_producer_grants WHERE collector_instance_id = $1 AND advisory_scope_id = $2`, advInst, advScope).Scan(&advGrantEpoch); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO workflow_runs (run_id, trigger_kind, status, requested_scope_set, requested_collector, created_at, updated_at)
		VALUES ('run-engaged-adv', 'schedule', 'completed', '[]'::jsonb, 'vulnerability_intelligence', $1, $1)`, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO workflow_work_items
		(work_item_id, run_id, collector_kind, collector_instance_id, source_system, scope_id, acceptance_unit_id, source_run_id, generation_id, status, attempt_count, current_claim_id, current_owner_id, current_fencing_token, created_at, updated_at)
		VALUES ('wi-engaged-adv', 'run-engaged-adv', 'vulnerability_intelligence', $1, 'vulnerability_intelligence', $2, $2, 'run-engaged-adv', $3, 'completed', 1, 'cl-adv-1', 'ow-adv-1', 11, $4, $4)`,
		advInst, advScope, advGen, now)

	seedActiveFactWithSystem(advScope, advGen, "cve-engaged-match", "vulnerability.cve", "vulnerability_intelligence", "vulnerability_intelligence", 11,
		`{"cve_id":"CVE-2026-9911","advisory_id":"GHSA-eng1-0001-0001","source":"osv","cvss_score":8.0,"severity":"HIGH"}`)
	seedActiveFactWithSystem(advScope, advGen, "aff-engaged-match", "vulnerability.affected_package", "vulnerability_intelligence", "vulnerability_intelligence", 11,
		`{"cve_id":"CVE-2026-9911","advisory_id":"GHSA-eng1-0001-0001","source":"osv","ecosystem":"npm","package_name":"lodash","package_id":"npm://registry.npmjs.org/lodash","purl":"pkg:npm/lodash","vulnerable_range":"< 4.17.21","patched_version":"4.17.21"}`)
	for i := range 13 {
		cve := fmt.Sprintf("CVE-2026-UNREL-%02d", i)
		advID := fmt.Sprintf("GHSA-unrel-%04d", i)
		seedActiveFactWithSystem(advScope, advGen, fmt.Sprintf("cve-engaged-unrel-%02d", i), "vulnerability.cve", "vulnerability_intelligence", "vulnerability_intelligence", 11,
			fmt.Sprintf(`{"cve_id":%q,"advisory_id":%q,"source":"osv","cvss_score":5.0,"severity":"MEDIUM"}`, cve, advID))
		seedActiveFactWithSystem(advScope, advGen, fmt.Sprintf("aff-engaged-unrel-%02d", i), "vulnerability.affected_package", "vulnerability_intelligence", "vulnerability_intelligence", 11,
			fmt.Sprintf(`{"cve_id":%q,"advisory_id":%q,"source":"osv","ecosystem":"npm","package_name":"unrelated-%02d","package_id":"npm://registry.npmjs.org/unrelated-%02d","purl":"pkg:npm/unrelated-%02d","vulnerable_range":"< 2.0.0"}`, cve, advID, i, i, i))
	}
	var advFactCount int
	var advFactSetSHA string
	if err := admin.QueryRowContext(ctx, `SELECT count(*), encode(sha256(convert_to(COALESCE(string_agg(fact_id||':'||fact_kind||':'||encode(sha256(convert_to(payload::text,'UTF8')),'hex'),',' ORDER BY fact_id),''),'UTF8')),'hex')
		FROM fact_records WHERE scope_id = $1 AND generation_id = $2`, advScope, advGen).Scan(&advFactCount, &advFactSetSHA); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_generation_receipts
		(receipt_id, registration_id, collector_instance_id, advisory_scope_id, advisory_generation_id,
		 work_item_id, claim_id, claim_fencing_token, claim_owner_id, producer_principal_oid,
		 pinned_producer_grant_epoch, pinned_registration_epoch, pinned_collector_instance_epoch,
		 pinned_configuration_sha256, pinned_desired_revision, pinned_max_age_seconds,
		 pinned_role_policy_revision, pinned_database_identity, fact_set_sha256, fact_count, status, completed_at, published_at)
		VALUES ('rcpt-engaged-adv', $1, $2, $3, $4, 'wi-engaged-adv', 'cl-adv-1', 11, 'ow-adv-1', $5, $6, $7, $8, $9, 1, 3600, $10, $11::uuid, $12, $13, 'published', $14, $14)`,
		advRegID, advInst, advScope, advGen, currentUserOID, advGrantEpoch, advRegEpoch, advCollectorEpoch, advConfigSHA, policyRev, dbIdentity, advFactSetSHA, advFactCount, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_generation_facts (receipt_id, fact_id, fact_kind, payload_sha256)
		SELECT 'rcpt-engaged-adv', fact_id, fact_kind, encode(sha256(convert_to(payload::text,'UTF8')),'hex')
		FROM fact_records WHERE scope_id = $1 AND generation_id = $2`, advScope, advGen)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_public_generations
		(registration_id, advisory_generation_id, approved_configuration_sha256, approved_authority_epoch, pinned_advisory_scope_epoch,
		 active, generation_receipt_id, producer_principal_oid, producer_grant_epoch, pinned_collector_instance_epoch,
		 protected_activation_epoch, fact_set_sha256, approved_observed_at, expires_at, approved_max_age_seconds, pinned_role_policy_revision, pinned_database_identity)
		VALUES ($1, $2, $3, $4, $5, TRUE, 'rcpt-engaged-adv', $6, $7, $8, $5, $9, $10::timestamptz, $10::timestamptz + INTERVAL '3600 seconds', 3600, $11, $12::uuid)`,
		advRegID, advGen, advConfigSHA, advRegEpoch, advScopeEpoch, currentUserOID, advGrantEpoch, advCollectorEpoch, advFactSetSHA, now, policyRev, dbIdentity)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_advisory_public_activations
		(collector_instance_id, advisory_scope_id, active_generation_id, activation_epoch, active)
		VALUES ($1, $2, $3, $4, TRUE)`, advInst, advScope, advGen, advScopeEpoch)
	if _, _, err := idxStore.SyncVulnCatalogIndex(ctx, advScope, advGen, []supplychaincore.VulnCatalogPackageKey{
		{FactID: "aff-engaged-match", CVEID: "CVE-2026-9911", AdvisoryID: "GHSA-eng1-0001-0001", KeyKind: supplychaincore.CatalogAssetKeyKindManifestName, Ecosystem: "npm", LookupKey: "npm:lodash", Source: "osv"},
	}, nil); err != nil {
		t.Fatalf("SyncVulnCatalogIndex: %v", err)
	}

	// 2. Seed REAL hosted scanner_image_targets (image://derived/...) row to verify non-leakage on gitScope.
	scannerCfg := `{"derive_from_running_images":true,"registry_domains":[{"authorization_domain":"hosted-dom","registry":"registry.hosted.invalid","base_url":"https://registry.hosted.invalid"}]}`
	mustExecProofRow(t, ctx, admin, `INSERT INTO collector_instances
		(instance_id, collector_kind, mode, enabled, claims_enabled, configuration, last_observed_at, created_at, updated_at)
		VALUES ($1, 'kubernetes_live', 'continuous', TRUE, TRUE, '{}'::jsonb, $3, $3, $3),
		       ($2, 'scanner_worker', 'continuous', TRUE, TRUE, $4::jsonb, $3, $3, $3)`, srcInst, scannerInst, now, scannerCfg)
	mustExecProofRow(t, ctx, admin, `INSERT INTO tenants (tenant_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ('tenant-eng', 'active', 'pol-rev-1', $1, $1)`, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO workspaces (tenant_id, workspace_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ('tenant-eng', 'ws-eng', 'active', 'pol-rev-1', $1, $1)`, now)
	seedActiveScope(t, ctx, admin, srcScope, srcGen, "kubernetes_live", "kubernetes_live")
	seedActiveScope(t, ctx, admin, derivedScope, derivedGen, "container_image", "scanner_worker")
	mustExecProofRow(t, ctx, admin, `INSERT INTO tenant_scope_grants
		(tenant_id, workspace_id, scope_id, subject_class, grant_source, policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ('tenant-eng', 'ws-eng', $1, 'container_image', 'static', 'pol-rev-1', $2, $2, $2)`, srcScope, now.Add(-time.Hour))

	var srcInstEpoch, regInstEpoch, tenantEpoch, wsEpoch, scopeGrantEpoch int64
	for _, eq := range []struct {
		dst *int64
		sql string
		arg []any
	}{
		{&srcInstEpoch, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'collector_instance' AND authority_key = jsonb_build_array($1::text)::text AND active`, []any{srcInst}},
		{&regInstEpoch, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'collector_instance' AND authority_key = jsonb_build_array($1::text)::text AND active`, []any{scannerInst}},
		{&tenantEpoch, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'tenant' AND authority_key = jsonb_build_array('tenant-eng'::text)::text AND active`, nil},
		{&wsEpoch, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'workspace' AND authority_key = jsonb_build_array('tenant-eng'::text, 'ws-eng'::text)::text AND active`, nil},
		{&scopeGrantEpoch, `SELECT authority_epoch FROM scanner_authority_epochs WHERE authority_kind = 'scope_grant' AND authority_key = jsonb_build_array('tenant-eng'::text, 'ws-eng'::text, $1::text, 'container_image'::text)::text AND active`, []any{srcScope}},
	} {
		if err := admin.QueryRowContext(ctx, eq.sql, eq.arg...).Scan(eq.dst); err != nil {
			t.Fatalf("read epoch (%s): %v", eq.sql, err)
		}
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_running_image_producer_grants
		(principal_oid, producer_instance_id, source_scope_id, producer_class, observation_class, contract_version, active)
		VALUES ($1, $2, $3, 'kubernetes_pod', 'running_container', 1, TRUE)`, currentUserOID, srcInst, srcScope)
	var imgGrantEpoch int64
	if err := admin.QueryRowContext(ctx, `SELECT grant_epoch FROM scanner_running_image_producer_grants WHERE producer_instance_id = $1 AND source_scope_id = $2`, srcInst, srcScope).Scan(&imgGrantEpoch); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_running_image_generations
		(producer_instance_id, source_scope_id, source_generation_id, principal_oid, collection_fence, producer_grant_epoch, producer_class, observation_class, status, observed_from, observed_through, consistency_class, expected_pages, expected_slots, manifest_sha256, publication_epoch)
		VALUES ($1, $2, $3, $4, 1, $5, 'kubernetes_pod', 'running_container', 'published', $6, $7, 'observed_interval', 1, 1, $8, 1)`,
		srcInst, srcScope, srcGen, currentUserOID, imgGrantEpoch, now.Add(-time.Hour), now, strings.Repeat("b", 64))
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_running_image_delivery_receipts
		(producer_instance_id, source_scope_id, source_generation_id, delivery_id, request_sha256)
		VALUES ($1, $2, $3, 'deliv-eng-1', $4)`, srcInst, srcScope, srcGen, strings.Repeat("a", 64))
	obsSHA := strings.Repeat("c", 64)
	var obsID int64
	if err := admin.QueryRowContext(ctx, `INSERT INTO scanner_running_image_observations
		(producer_instance_id, source_scope_id, source_generation_id, delivery_id, object_id, slot_id, producer_class, observation_class,
		 registry, repository, runtime_image_reference, runtime_digest, runtime_digest_kind, payload_sha256)
		VALUES ($1, $2, $3, 'deliv-eng-1', 'pod-eng-1', 'slot-eng-1', 'kubernetes_pod', 'running_container',
		        'registry.hosted.invalid', 'acme/web', 'registry.hosted.invalid/acme/web:1.0', $4, 'manifest', $5)
		RETURNING observation_id`, srcInst, srcScope, srcGen, derivedDigest, obsSHA).Scan(&obsID); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_running_image_active_scopes
		(producer_instance_id, source_scope_id, published_generation_id, activation_epoch, active, published_at)
		VALUES ($1, $2, $3, 1, TRUE, $4)`, srcInst, srcScope, srcGen, now)

	var regDomainSHA string
	if err := admin.QueryRowContext(ctx, `SELECT encode(sha256(convert_to(domain.value::text,'UTF8')),'hex')
		FROM collector_instances AS scanner, jsonb_array_elements(scanner.configuration->'registry_domains') AS domain(value)
		WHERE scanner.instance_id = $1 AND domain.value->>'authorization_domain' = 'hosted-dom'`, scannerInst).Scan(&regDomainSHA); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_image_targets
		(scan_scope_id, authorization_namespace, tenant_id, workspace_id, subject_class, authorization_domain, manifest_digest, completed_at)
		VALUES ($1, 'hosted', 'tenant-eng', 'ws-eng', 'container_image', 'hosted-dom', $2, $3)`, derivedScope, derivedDigest, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_image_target_sources
		(binding_id, scan_scope_id, source_fact_id, source_collector_instance_id, source_scope_id, source_generation_id,
		 source_payload_sha256, scanner_collector_instance_id, policy_revision_hash, registry, repository, runtime_digest, runtime_digest_kind,
		 runtime_image_reference, registry_domain_config_sha256, validated_at, canonical_observation_id,
		 pinned_producer_principal_oid, pinned_source_activation_epoch, pinned_producer_grant_epoch, pinned_source_instance_epoch,
		 pinned_tenant_epoch, pinned_workspace_epoch, pinned_scope_grant_epoch, pinned_registry_epoch, pinned_role_policy_revision, pinned_database_identity)
		VALUES ('bind-eng-target', $1, 'src-fact-1', $2, $3, $4, $5, $6, 'pol-rev-1', 'registry.hosted.invalid', 'acme/web', $7, 'manifest',
		        'registry.hosted.invalid/acme/web:1.0', $8, $9, $10, $11, 1, $12, $13, $14, $15, $16, $17, $18, $19::uuid)`,
		derivedScope, srcInst, srcScope, srcGen, obsSHA, scannerInst, derivedDigest, regDomainSHA, now, obsID,
		currentUserOID, imgGrantEpoch, srcInstEpoch, tenantEpoch, wsEpoch, scopeGrantEpoch, regInstEpoch, policyRev, dbIdentity)

	var authVectorJSON string
	if err := admin.QueryRowContext(ctx, `SELECT jsonb_build_object(
		'source_activation_epoch',1,'producer_grant_epoch',$1::bigint,'source_instance_epoch',$2::bigint,
		'tenant_epoch',$3::bigint,'workspace_epoch',$4::bigint,'scope_grant_epoch',$5::bigint,
		'registry_epoch',$6::bigint,'role_policy_revision',$7::bigint,'database_identity',$8::text)::text`,
		imgGrantEpoch, srcInstEpoch, tenantEpoch, wsEpoch, scopeGrantEpoch, regInstEpoch, policyRev, dbIdentity).Scan(&authVectorJSON); err != nil {
		t.Fatal(err)
	}
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_image_target_attempts
		(work_item_id, scan_scope_id, binding_id, status, created_at, finished_at, claim_id, claim_fencing_token, claim_owner_id, completed_authority_vector)
		VALUES ('wi-eng-target', $1, 'bind-eng-target', 'completed', $2, $2, 'cl-tgt-1', 1, 'ow-tgt-1', $3::jsonb)`,
		derivedScope, now, authVectorJSON)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_image_scan_results
		(result_receipt_id, work_item_id, binding_id, scan_scope_id, scan_generation_id, claim_id, claim_fencing_token, claim_owner_id, completed_authority_vector, completed_at)
		VALUES ('rcpt-eng-target', 'wi-eng-target', 'bind-eng-target', $1, $2, 'cl-tgt-1', 1, 'ow-tgt-1', $3::jsonb, $4)`,
		derivedScope, derivedGen, authVectorJSON, now)

	seedActiveFactWithSystem(derivedScope, derivedGen, "sw-derived-eng-1", facts.ScannerWorkerAnalysisFactKind, "scanner_worker", "scanner_worker", 1,
		`{"analyzer":"os_packages","target_kind":"container_image","target_locator_hash":"`+derivedDigest+`","analysis_status":"completed","coverage_status":"scanned","result_count":1,"fact_count":1,"image_reference":"registry.hosted.invalid/acme/web:1.0","image_digest":"`+derivedDigest+`","evidence_source":"filesystem","extraction_reason":"scanned"}`)
	seedActiveFactWithSystem(derivedScope, derivedGen, "os-derived-eng-1", "vulnerability.os_package", "os_package_vulnerability", "scanner_worker", 1,
		`{"distro":"alpine","distro_version":"3.19","package_manager":"apk","name":"openssl","arch":"x86_64","repository_class":"vendor","vendor_advisory_source":"alpine","installed_version_raw":"3.1.4-r1","purl":"pkg:apk/alpine/openssl@3.1.4-r1?arch=x86_64&distro=alpine-3.19"}`)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scanner_image_scan_fact_associations
		(fact_id, result_receipt_id, scan_scope_id, scan_generation_id, fact_kind, payload_sha256, fencing_token)
		SELECT fact_id, 'rcpt-eng-target', $1, $2, fact_kind, encode(sha256(convert_to(payload::text,'UTF8')),'hex'), 1
		FROM fact_records WHERE scope_id = $1 AND generation_id = $2`, derivedScope, derivedGen)

	writer := &captureOnlyImpactWriter{}
	handler := supplychaincore.SupplyChainImpactHandler{
		FencingTokenIssuer:              supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: sqldb},
		FactLoader:                      factstore.NewFactStore(sqldb),
		AuthorizedEvidenceLoader:        supplyimpact.NewAuthorizedSupplyChainImpactEvidenceLoader(sqldb, factstore.AuthorizedImpactFactStoreSeams()),
		RequireAuthorizedEvidenceLoader: true,
		Writer:                          writer,
		CatalogAssetIndex:               idxStore,
		AssetIndexBackfillEnabled:       true,
		AssetOwnedEvaluationEnabled:     true,
		EvidenceBudget:                  8,
	}

	gitRes, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent:engaged-git",
		ScopeID:      gitScope,
		GenerationID: gitGen,
		SourceSystem: "git",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "engaged Stage 2B-1 git scope proof",
	})
	if err != nil {
		t.Fatalf("Handle(git-repository-scope) under ProtectionEngaged failed: %v", err)
	}
	var syncedGitKeys int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1`, gitScope).Scan(&syncedGitKeys); err != nil {
		t.Fatalf("query asset_dependency_keys for gitScope: %v", err)
	}
	if syncedGitKeys == 0 {
		t.Fatalf("asset_dependency_keys = 0 for %s after engaged git pass, want > 0", gitScope)
	}
	if writer.write.PartialEvidence || gitRes.SubSignals["evidence_truncated_budget"] != 0 {
		t.Fatalf("gitScope exhausted budget with unrelated registered advisories: partial=%v causes=%v budget_trunc=%v",
			writer.write.PartialEvidence, writer.write.PartialCauses, gitRes.SubSignals["evidence_truncated_budget"])
	}
	if len(writer.write.ScanPublications) != 0 {
		t.Fatalf("hosted image://derived ScanPublications leaked into gitScope: %+v", writer.write.ScanPublications)
	}
	var matchedLodash bool
	for _, f := range writer.write.Findings {
		if f.ScanTargetID != "" || len(f.AuthorityDependencies) > 0 {
			t.Fatalf("hosted image://derived finding leaked into gitScope: %+v", f)
		}
		if f.CVEID == "CVE-2026-9911" {
			matchedLodash = true
		}
	}
	if !matchedLodash {
		t.Fatalf("gitScope findings = %+v, want matching finding for CVE-2026-9911", writer.write.Findings)
	}

	// 3. Non-derived image: scope with raw unreceipted OS/scanner facts must fail closed (policy_unavailable)
	// and preserve its pre-seeded asset_dependency_keys count = 1 (never wipe to 0).
	_, imgErr := handler.Handle(ctx, reducercontract.Intent{
		IntentID:     "intent:engaged-img",
		ScopeID:      imgScope,
		GenerationID: imgGen,
		SourceSystem: "scanner_worker",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "engaged Stage 2B-1 non-derived image scope proof",
	})
	if imgErr == nil {
		t.Fatal("Handle(image:alpine:3.19) with unreceipted OS facts succeeded, want policy_unavailable fail-closed error")
	}
	var retryable interface{ FailureClass() string }
	if !errors.As(imgErr, &retryable) || retryable.FailureClass() != "authorized_impact_coverage_incomplete" || !strings.Contains(imgErr.Error(), "policy_unavailable") {
		t.Fatalf("Handle(image:alpine:3.19) error = %v, want authorized_impact_coverage_incomplete (policy_unavailable)", imgErr)
	}
	var imgKeyCount int
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1`, imgScope).Scan(&imgKeyCount); err != nil {
		t.Fatal(err)
	}
	if imgKeyCount != 1 {
		t.Fatalf("asset_dependency_keys for %s = %d, want 1 preserved (must not be wiped on policy_unavailable)", imgScope, imgKeyCount)
	}

	// 4. BackfillRunner under engaged protection preserves authority boundaries and never wipes imgScope keys.
	mustExecProofRow(t, ctx, admin, `DELETE FROM supply_chain_impact_catalog_asset_index_state`)
	ownerV2 := evidence.SupplyChainImpactOwnerScopeFill{DB: sqldb, MarkerName: evidence.SupplyChainImpactOwnerScopeFillV2Marker}
	triggerStore := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb)
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   50,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	runner := supplychainindex.BackfillRunner{
		Store:                       idxStore,
		ChunkSize:                   50,
		AssetOwnedEvaluationEnabled: true,
		OwnerScopeV2Fn: func(stepCtx context.Context) (bool, int64, error) {
			rep, err := ownerV2.RunStep(stepCtx)
			return rep.Complete, rep.Filled, err
		},
		ExtractVulnCatalogKeys: supplychaincore.ExtractVulnCatalogKeys,
		ExtractAssetKeys:       supplychaincore.ExtractAssetKeys,
	}
	for i := range 30 {
		rep, err := runner.RunStep(ctx)
		if err != nil {
			t.Fatalf("BackfillRunner.RunStep(%d): %v", i, err)
		}
		for range 10 {
			b, err := consumer.ProcessBatch(ctx, fmt.Sprintf("engaged-bf-%d", i))
			if err != nil {
				t.Fatalf("consumer.ProcessBatch: %v", err)
			}
			if b.Claimed == 0 {
				break
			}
		}
		mustExecProofRow(t, ctx, admin, `UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, payload = payload - 'stage2b1_backfill'
			WHERE stage = 'reducer' AND domain = 'supply_chain_impact' AND status IN ('pending','claimed','running','retrying') AND payload->>'stage2b1_backfill' = 'true'`)
		if rep.Complete {
			break
		}
	}
	if err := admin.QueryRowContext(ctx, `SELECT count(*) FROM asset_dependency_keys WHERE asset_scope_id = $1`, imgScope).Scan(&imgKeyCount); err != nil {
		t.Fatal(err)
	}
	if imgKeyCount != 1 {
		t.Fatalf("after BackfillRunner under ProtectionEngaged, asset_dependency_keys for %s = %d, want 1 preserved", imgScope, imgKeyCount)
	}
}

// TestReopenHolderStage2B1BackfillSkipsUnsafeDeadLetterLive proves on live PG18
// under -race that an unsafe dead_letter row under Stage2B1Backfill=true
// returns FanOutDeadLetterSkipped, leaves status='dead_letter' and payload
// completely unmutated (no stage2b1_backfill key), and increments
// DeadLetterSkipped == 1 in supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer.ProcessBatch.
func TestReopenHolderStage2B1BackfillSkipsUnsafeDeadLetterLive(t *testing.T) {
	ctx, admin, _ := openEngagedProofClone(t)
	sqldb := postgres.SQLDB{DB: admin}
	now := time.Now().UTC().Truncate(time.Second)

	const scopeID, genID, wiID = "git-repository-scope:repository:unsafe-dl-2b1", "gen-unsafe-dl-2b1", "wi-unsafe-dl-2b1"
	unsafeClass := recovery.UnsafeReplayFailureClasses()[0]

	mustExecProofRow(t, ctx, admin, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
		partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1,'repository','git',$1,'git',$1,$2,$2,'active',NULL,'{}'::jsonb)`, scopeID, now)
	mustExecProofRow(t, ctx, admin, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at,
		status, activated_at, payload) VALUES ($1,$2,'snapshot',$3,$3,'active',$3,'{}'::jsonb)`, genID, scopeID, now)
	mustExecProofRow(t, ctx, admin, `UPDATE ingestion_scopes SET active_generation_id=$1 WHERE scope_id=$2`, genID, scopeID)
	mustExecProofRow(t, ctx, admin, `INSERT INTO fact_work_items (
		work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
		failure_class, failure_message, visible_at, created_at, updated_at, payload
	) VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'dead_letter', 3, $4, 'unsafe input', NOW(), NOW(), NOW(), '{"existing_key":"keep_me"}'::jsonb)`,
		wiID, scopeID, genID, unsafeClass)

	var beforePayload string
	if err := admin.QueryRowContext(ctx, `SELECT payload::text FROM fact_work_items WHERE work_item_id = $1`, wiID).Scan(&beforePayload); err != nil {
		t.Fatalf("read initial payload: %v", err)
	}

	fanOut := supplyfanout.SupplyChainImpactFanOutStore{DB: sqldb, Beginner: sqldb, LeaseOwner: "unsafe-dl-reopen"}
	res, err := fanOut.ReopenHolderDetailed(ctx, scopeID, supplychaincore.FanOutOrigin{
		SourceScopeID:    "backfill://stage2b1",
		Stage2B1Backfill: true,
	})
	if err != nil {
		t.Fatalf("ReopenHolderDetailed(Stage2B1Backfill=true) error = %v", err)
	}
	if res.Outcome != supplychaincore.FanOutDeadLetterSkipped || res.PriorFailureClass != unsafeClass {
		t.Fatalf("ReopenHolderDetailed outcome = %+v, want FanOutDeadLetterSkipped/%q", res, unsafeClass)
	}

	var status, afterPayload string
	var hasBackfillKey bool
	if err := admin.QueryRowContext(ctx, `SELECT status, payload::text, payload ? 'stage2b1_backfill' FROM fact_work_items WHERE work_item_id = $1`, wiID).Scan(&status, &afterPayload, &hasBackfillKey); err != nil {
		t.Fatalf("read post-reopen row: %v", err)
	}
	if status != "dead_letter" || hasBackfillKey || afterPayload != beforePayload {
		t.Fatalf("unsafe dead_letter mutated by ReopenHolderDetailed: status=%q hasBackfillKey=%v before=%s after=%s", status, hasBackfillKey, beforePayload, afterPayload)
	}

	// Drive the same row through supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer.ProcessBatch with a stage2b1_backfill trigger.
	triggerStore := supplyfanout.NewSupplyChainImpactAssetDirtyTriggerStore(sqldb)
	if _, _, err := triggerStore.EnqueueAssetDirtyTriggers(ctx, []supplychaincore.AssetDirtyTrigger{
		{AssetScopeID: scopeID, TriggerReason: supplychaincore.TriggerReasonStage2B1Backfill, SourceScopeID: "backfill://stage2b1"},
	}); err != nil {
		t.Fatalf("EnqueueAssetDirtyTriggers: %v", err)
	}
	consumer := supplyfanout.SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       triggerStore,
		Reopener:                    fanOut,
		BatchSize:                   10,
		LeaseDuration:               30 * time.Second,
		AssetOwnedEvaluationEnabled: true,
	}
	batch, err := consumer.ProcessBatch(ctx, "unsafe-dl-consumer")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if batch.Claimed != 1 || batch.Completed != 1 || batch.DeadLetterSkipped != 1 {
		t.Fatalf("consumer batch report = %+v, want Claimed=1 Completed=1 DeadLetterSkipped=1", batch)
	}
	if err := admin.QueryRowContext(ctx, `SELECT status, payload::text, payload ? 'stage2b1_backfill' FROM fact_work_items WHERE work_item_id = $1`, wiID).Scan(&status, &afterPayload, &hasBackfillKey); err != nil {
		t.Fatalf("read post-consumer row: %v", err)
	}
	if status != "dead_letter" || hasBackfillKey || afterPayload != beforePayload {
		t.Fatalf("unsafe dead_letter mutated by consumer: status=%q hasBackfillKey=%v before=%s after=%s", status, hasBackfillKey, beforePayload, afterPayload)
	}
}
