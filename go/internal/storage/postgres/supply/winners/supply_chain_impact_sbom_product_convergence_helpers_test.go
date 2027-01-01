// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

func openSBOMConvLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the #11743 live convergence proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	t.Cleanup(cancel)

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(24)
	t.Cleanup(func() { _ = db.Close() })
	if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	if err := settleSupportsWithBackfill(ctx, db); err != nil {
		t.Fatalf("settle supports: %v", err)
	}
	cleanup := func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM supply_chain_impact_finding_supports WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM supply_chain_impact_write_admission WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM supply_chain_impact_scope_pass_state WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM fact_work_items WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM fact_records WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `UPDATE ingestion_scopes SET active_generation_id = NULL WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM scope_generations WHERE scope_id LIKE $1`, prefix+"%")
		_, _ = db.ExecContext(cleanCtx, `DELETE FROM ingestion_scopes WHERE scope_id LIKE $1`, prefix+"%")
	}
	cleanup()
	t.Cleanup(cleanup)
	return ctx, db
}

func newSBOMConvHandler(db *sql.DB, owner string, now time.Time) (reducerqueue.ReducerQueue, supplychaincore.SupplyChainImpactHandler) {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, owner, time.Minute)
	queue.RetryDelay = 100 * time.Millisecond
	queue.MaxAttempts = 5
	queue.ClaimDomains = []reducercontract.Domain{reducercontract.DomainSupplyChainImpact}
	fanOut := supplyfanout.SupplyChainImpactFanOutStore{
		Beginner:   postgres.SQLDB{DB: db},
		DB:         postgres.SQLDB{DB: db},
		LeaseOwner: owner,
		Now:        func() time.Time { return now },
	}
	handler := supplychaincore.SupplyChainImpactHandler{
		FactLoader:             factstore.NewFactStore(postgres.SQLDB{DB: db}),
		FencingTokenIssuer:     supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
		Writer:                 supplychaincore.PostgresSupplyChainImpactWriter{DB: supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}, Now: func() time.Time { return now }},
		FanOut:                 fanOut,
		CriteriaExpansionBound: &supplychaincore.SupplyChainImpactCriteriaExpansionBound{},
		Now:                    func() time.Time { return now },
	}
	return queue, handler
}

func seedSBOMConvScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, scopeKind string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'synthetic', $1, 'synthetic', $1, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (scope_id) DO NOTHING`, scopeID, scopeKind, at); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = $2
WHERE scope_id = $1 AND status = 'active'`, scopeID, at); err != nil {
		t.Fatalf("supersede prior generation %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`, genID, scopeID, at); err != nil {
		t.Fatalf("insert generation %s: %v", genID, err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		t.Fatalf("activate generation %s: %v", genID, err)
	}
}

func seedSBOMConvWorkItem(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, status, payload string, attempts int) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
  work_item_id, scope_id, generation_id, stage, domain, status,
  attempt_count, visible_at, created_at, updated_at, payload
) VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', $4, $5, now() - interval '1 second', now(), now(), $6::jsonb)`,
		"wi:"+genID, scopeID, genID, status, attempts, payload); err != nil {
		t.Fatalf("seed work item %s: %v", genID, err)
	}
}

func seedSBOMImageFacts(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, cpe, version, purl, digest, repo string, at time.Time) {
	t.Helper()
	store := factstore.NewFactStore(postgres.SQLDB{DB: db})
	docID := "doc:" + scopeID
	env := func(suffix, kind string, payload map[string]any) facts.Envelope {
		id := genID + ":" + suffix
		return facts.Envelope{
			FactID: id, ScopeID: scopeID, GenerationID: genID, FactKind: kind, StableFactKey: scopeID + ":" + suffix,
			SchemaVersion: "1.0.0", CollectorKind: "synthetic", SourceConfidence: facts.SourceConfidenceReported,
			ObservedAt: at, Payload: payload,
			SourceRef: facts.Ref{SourceSystem: "synthetic", ScopeID: scopeID, GenerationID: genID, FactKey: id},
		}
	}
	if err := store.UpsertFacts(ctx, []facts.Envelope{
		env("comp", chain.SBOMComponentFactKind, map[string]any{"document_id": docID, "cpe": cpe, "version": version, "purl": purl}),
		env("att", reducercontract.SBOMAttestationAttachmentFactKind, map[string]any{
			"document_id": docID, "subject_digest": digest, "attachment_status": "attached_verified", "canonical_writes": 1,
		}),
		env("img", reducercontract.ContainerImageIdentityFactKind, map[string]any{
			"digest": digest, "repository_id": repo, "image_ref": "registry.example.com/" + scopeID + "@" + digest, "canonical_writes": 1,
		}),
	}); err != nil {
		t.Fatalf("upsert sbom facts %s: %v", scopeID, err)
	}
}

func seedNVDFacts(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID, cveID string, prodPayload map[string]any, at time.Time) {
	t.Helper()
	store := factstore.NewFactStore(postgres.SQLDB{DB: db})
	envs := []facts.Envelope{{
		FactID: genID + ":cve", ScopeID: scopeID, GenerationID: genID, FactKind: chain.VulnerabilityCVEFactKind,
		StableFactKey: scopeID + ":cve:" + cveID, SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
		CollectorKind: "synthetic", SourceConfidence: facts.SourceConfidenceReported, ObservedAt: at,
		Payload:   map[string]any{"advisory_id": cveID, "cve_id": cveID, "source": "nvd", "cvss_score": 8.6, "status": "Analyzed"},
		SourceRef: facts.Ref{SourceSystem: "synthetic", ScopeID: scopeID, GenerationID: genID, FactKey: genID + ":cve"},
	}}
	if prodPayload != nil {
		envs = append(envs, facts.Envelope{
			FactID: genID + ":prod", ScopeID: scopeID, GenerationID: genID, FactKind: chain.VulnerabilityAffectedProductFactKind,
			StableFactKey: scopeID + ":prod:" + cveID, SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
			CollectorKind: "synthetic", SourceConfidence: facts.SourceConfidenceReported, ObservedAt: at,
			Payload:   prodPayload,
			SourceRef: facts.Ref{SourceSystem: "synthetic", ScopeID: scopeID, GenerationID: genID, FactKey: genID + ":prod"},
		})
	}
	if err := store.UpsertFacts(ctx, envs); err != nil {
		t.Fatalf("upsert nvd facts %s: %v", genID, err)
	}
}

func countActiveCVESupports(t *testing.T, ctx context.Context, db *sql.DB, prefix, cveID string) map[string]int {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT s.scope_id, count(*)
FROM supply_chain_impact_finding_supports AS s
JOIN ingestion_scopes AS sc
  ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
WHERE s.scope_id LIKE $1 AND s.cve_id = $2
GROUP BY s.scope_id`, prefix+"%", cveID)
	if err != nil {
		t.Fatalf("count supports: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var scope string
		var n int
		if err := rows.Scan(&scope, &n); err != nil {
			t.Fatalf("scan supports: %v", err)
		}
		out[scope] = n
	}
	return out
}
