// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// liveSQLDB adapts a *sql.DB to the db contracts for live proofs,
// mirroring the root package SQLDB adapter.
type liveSQLDB struct{ DB *sql.DB }

func (d liveSQLDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, query, args...)
}

func (d liveSQLDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.DB.QueryContext(ctx, query, args...)
}

func (d liveSQLDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return liveSQLTx{Tx: tx}, nil
}

// liveSQLTx adapts a *sql.Tx to db.Transaction.
type liveSQLTx struct{ Tx *sql.Tx }

func (t liveSQLTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, args...)
}

func (t liveSQLTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t liveSQLTx) Commit() error   { return t.Tx.Commit() }
func (t liveSQLTx) Rollback() error { return t.Tx.Rollback() }

// applyLiveBootstrap applies the bootstrap migration layout into a fresh
// disposable database, skipping public-only definitions. Checksum
// bookkeeping is not needed by these proofs.
func applyLiveBootstrap(ctx context.Context, database *sql.DB) error {
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := database.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

// openIsolatedLiveDB mirrors the root test helper for internal live
// proofs that moved with the retirement store.
func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, adminDSN, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		return applyLiveBootstrap(ctx, database)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

// Census seed helpers copied from the root census proofs, which stay in
// the root package; the purge lock-budget proof seeds the same rows.

type censusSeedStatement struct {
	name      string
	repoLevel bool
	sql       string
}

var censusSeedStatements = []censusSeedStatement{
	{name: "reducer_readiness_waits", sql: `INSERT INTO reducer_readiness_waits
		(scope_id, domain, first_deferred_at, missing_fingerprint, updated_at)
		VALUES ($1, 'd1', NOW(), 'fp', NOW())`},
	{name: "crossplane_satisfied_by_redrive_state", sql: `INSERT INTO crossplane_satisfied_by_redrive_state
		(xrd_scope_id, xrd_generation_id, status, updated_at) VALUES ($1, $2, 'queued', NOW())`},
	{name: "crossplane_satisfied_by_redrive_target_ledger", sql: `INSERT INTO crossplane_satisfied_by_redrive_target_ledger
		(target_scope_id, xrd_group, xrd_claim_kind, redriven_at) VALUES ($1, 'g.example', 'Claim', NOW())`},
	{name: "service_materialization_generations", sql: `INSERT INTO service_materialization_generations
		(generation_id, service_id, trigger_kind, observed_at, ingested_at, status, scope_id)
		VALUES ($1 || '-svc', 'svc-' || $1, 'push', NOW(), NOW(), 'superseded', $1)`},
	{name: "service_evidence_snapshots", sql: `INSERT INTO service_evidence_snapshots
		(generation_id, service_id, evidence_family, service_evidence_key, payload_hash, observed_at)
		VALUES ($1 || '-svc', 'svc-' || $1, 'fam', 'k1', 'h', NOW()), ($1 || '-svc', 'svc-' || $1, 'fam', 'k2', 'h', NOW())`},
	{name: "relationship_generations", sql: `INSERT INTO relationship_generations
		(generation_id, scope, status, created_at) VALUES ($1 || '-relgen', $1, 'active', NOW())`},
	// Evidence under the relationship generation id and under the scope's own
	// generation id: the purge predicate reaches both maps.
	{name: "relationship_evidence_facts", sql: `INSERT INTO relationship_evidence_facts
		(evidence_id, generation_id, evidence_kind, relationship_type, confidence, rationale, details, observed_at)
		VALUES ($1 || '-ev1', $1 || '-relgen', 'k', 'DEPLOYS', 1, 'r', '{}', NOW()),
		       ($1 || '-ev2', $2, 'k', 'DEPLOYS', 1, 'r', '{}', NOW())`},
	{name: "relationship_candidates", sql: `INSERT INTO relationship_candidates
		(candidate_id, generation_id, relationship_type, confidence, evidence_count, rationale, details)
		VALUES ($1 || '-cand', $1 || '-relgen', 'DEPLOYS', 1, 1, 'r', '{}')`},
	{name: "projection_decisions", repoLevel: true, sql: `INSERT INTO projection_decisions
		(decision_id, decision_type, repository_id, source_run_id, work_item_id, subject,
		 confidence_score, confidence_reason, provenance_summary, created_at)
		VALUES ($1 || '-d1', 't', $1, 'run', 'w', 's', 1, 'r', '{}', NOW()),
		       ($1 || '-d2', 't', $1, 'run', 'w', 's', 1, 'r', '{}', NOW())`},
	{name: "projection_decision_evidence", repoLevel: true, sql: `INSERT INTO projection_decision_evidence
		(evidence_id, decision_id, evidence_kind, detail, created_at)
		VALUES ($1 || '-pe1', $1 || '-d1', 'k', '{}', NOW()), ($1 || '-pe2', $1 || '-d2', 'k', '{}', NOW())`},
	{name: "config_artifact_paths", repoLevel: true, sql: `INSERT INTO config_artifact_paths
		(repo_id, raw_path, relative_path, evidence_kind, name_scoped)
		VALUES ($1, 'a.yaml', 'a.yaml', 'k', false)`},
	{name: "content_file_ref_deltas", repoLevel: true, sql: `INSERT INTO content_file_ref_deltas
		(repo_id, ref, relative_path, content, content_hash, is_deleted, indexed_at)
		VALUES ($1, 'feature', 'a.go', 'x', 'h', false, NOW())`},
	{name: "content_file_ref_delta_bases", repoLevel: true, sql: `INSERT INTO content_file_ref_delta_bases
		(repo_id, ref, base_default_sha, updated_at) VALUES ($1, 'feature', 'sha', NOW())`},
	{name: "code_function_fingerprint", repoLevel: true, sql: `INSERT INTO code_function_fingerprint
		(entity_id, repo_id, fp_exact, token_count, indexed_at) VALUES ($1 || '-fn', $1, 'fp', 3, NOW())`},
	{name: "code_fingerprint_band", repoLevel: true, sql: `INSERT INTO code_fingerprint_band
		(repo_id, band_no, band_hash, entity_id) VALUES ($1, 1, 'bh', $1 || '-fn')`},
	{name: "function_summaries", repoLevel: true, sql: `INSERT INTO function_summaries
		(function_id, effects, version, structural_hash, repo, updated_at)
		VALUES ($1 || '-f', '{}', 'v', 'sh', $1, NOW())`},
	{name: "function_sources", repoLevel: true, sql: `INSERT INTO function_sources
		(function_id, param_index, kind, repo, updated_at) VALUES ($1 || '-f', 0, 'k', $1, NOW())`},
	{name: "function_graph_ids", repoLevel: true, sql: `INSERT INTO function_graph_ids
		(function_id, uid, repo, updated_at) VALUES ($1 || '-f', 'uid', $1, NOW())`},
	{name: "infra_resource_entities", repoLevel: true, sql: `INSERT INTO infra_resource_entities
		(entity_id, repo_id, scope_id, relative_path, label, entity_name, updated_at)
		VALUES ($1 || '-infra', $1, '', 'main.tf', 'TerraformResource', 'r', NOW())`},
	// An infra-typed content entity: its delete fires the migration 109 row
	// trigger that marks the repository dirty again unless the session is a
	// derive session.
	{name: "content_entities", repoLevel: true, sql: `INSERT INTO content_entities
		(entity_id, repo_id, relative_path, entity_type, entity_name, start_line, end_line, source_cache, indexed_at)
		VALUES ($1 || '-tf', $1, 'main.tf', 'TerraformResource', 'r', 1, 1, '', NOW())`},
	{name: "infra_resource_entity_dirty_repos", repoLevel: true, sql: `INSERT INTO infra_resource_entity_dirty_repos
		(repo_id, marked_at) VALUES ($1, NOW()) ON CONFLICT DO NOTHING`},
}

// seedCensus2eRows writes the #10820 rows for a partition. scopeIDs must
// already exist with a "<scope>-gen-old" generation.
func seedCensus2eRows(t *testing.T, ctx context.Context, database *sql.DB, partition string, scopeIDs []string) {
	t.Helper()
	for _, stmt := range censusSeedStatements {
		if stmt.repoLevel {
			if _, err := database.ExecContext(ctx, stmt.sql, partition); err != nil {
				t.Fatalf("seed %s: %v", stmt.name, err)
			}
			continue
		}
		for _, scopeID := range scopeIDs {
			args := []any{scopeID, scopeID + "-gen-old"}
			if !strings.Contains(stmt.sql, "$2") {
				args = args[:1]
			}
			if _, err := database.ExecContext(ctx, stmt.sql, args...); err != nil {
				t.Fatalf("seed %s for %s: %v", stmt.name, scopeID, err)
			}
		}
	}
	// A dependency Variable fact: deleting it with the scope cascade fires
	// the migration 139 trigger that marks the scope dirty.
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
		(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key,
		 observed_at, ingested_at, payload, domain_family)
		VALUES ($1, $2, $3, 'content_entity', $1, 'git', $1, NOW(), NOW(),
		 '{"entity_type":"Variable","config_kind":"dependency"}'::jsonb, fact_domain_family('content_entity'))`,
		scopeIDs[0]+"-dep-fact", scopeIDs[0], scopeIDs[0]+"-gen-old"); err != nil {
		t.Fatalf("seed dependency fact: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO package_manifest_consumption_key_dirty_scopes
		(scope_id, marked_at) VALUES ($1, NOW()) ON CONFLICT DO NOTHING`, scopeIDs[0]); err != nil {
		t.Fatalf("seed consumption dirty scope: %v", err)
	}
}

// censusNeighborPartition and censusNeighborScopes are the prefix neighbor the
// census proof leaves untouched: its partition key and scope ids extend the
// retired repository's ("PARTITION:purge-live", "purge-live-main",
// "purge-live-ref") by a suffix, so any purge or count predicate that matches
// by prefix instead of exactly would reach it.
const censusNeighborPartition = "PARTITION:purge-live-2"

var censusNeighborScopes = []string{"purge-live-main-2", "purge-live-ref-2"}

func seedCensusNeighbor(t *testing.T, ctx context.Context, database *sql.DB) (string, []string) {
	t.Helper()
	for _, scopeID := range censusNeighborScopes {
		if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			 observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, 'repository', 'git', $2, 'git_collector', $3, NOW(), NOW(), 'active', NULL, '{}'::jsonb)`,
			scopeID, "key-"+scopeID, censusNeighborPartition); err != nil {
			t.Fatalf("seed neighbor scope %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
			VALUES ($1, $2, 'push', NOW(), NOW(), 'active', '{}'::jsonb)`, scopeID+"-gen-old", scopeID); err != nil {
			t.Fatalf("seed neighbor generation %s: %v", scopeID, err)
		}
	}
	seedCensus2eRows(t, ctx, database, censusNeighborPartition, censusNeighborScopes)
	return censusNeighborPartition, censusNeighborScopes
}

// Purge live seed helpers copied from the external purge proofs.

func seedPurgeLiveScope(t *testing.T, ctx context.Context, database *sql.DB, partition string) []string {
	t.Helper()
	scopeIDs := []string{"purge-live-main", "purge-live-ref"}
	for _, scopeID := range scopeIDs {
		if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
			(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			 observed_at, ingested_at, status, active_generation_id, payload)
			VALUES ($1, 'repository', 'git', $2, 'git_collector', $3, NOW(), NOW(), 'active', NULL, '{}'::jsonb)`,
			scopeID, "key-"+scopeID, partition); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		for _, gen := range []struct {
			id, status string
		}{{scopeID + "-gen-old", "superseded"}, {scopeID + "-gen-failed", "failed"}} {
			if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
				(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
				VALUES ($1, $2, 'push', NOW(), NOW(), $3, '{}'::jsonb)`, gen.id, scopeID, gen.status); err != nil {
				t.Fatalf("seed generation %s: %v", gen.id, err)
			}
			if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
				(work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
				VALUES ($1, $2, $3, 'reducer', 'd1', 'superseded', NOW(), NOW())`,
				"purge-live-w-"+gen.id, scopeID, gen.id); err != nil {
				t.Fatalf("seed work row %s: %v", gen.id, err)
			}
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO repository_reindex_requests (scope_id, requested_at)
			VALUES ($1, NOW())`, scopeID); err != nil {
			t.Fatalf("seed reindex request %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO repository_selection_observations
			(scope_id, selector_id, selector_kind, selector_owner, state,
			 state_since, state_cycle_count, evaluated_at, liveness_window_seconds)
			VALUES ($1, 'sel-1', 'explicit', 'owner', 'selected', NOW(), 1, NOW(), 60)`, scopeID); err != nil {
			t.Fatalf("seed selection observation %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO shared_projection_intents
			(intent_id, projection_domain, partition_key, scope_id, repository_id,
			 source_run_id, generation_id, payload, created_at)
			VALUES ($1, 'd1', $2, $3, $2, 'run-1', $4, '{}'::jsonb, NOW())`,
			"purge-live-intent-"+scopeID, partition, scopeID, scopeID+"-gen-old"); err != nil {
			t.Fatalf("seed shared intent %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO shared_projection_unroutable_intents
			(intent_id, projection_domain, partition_key, repository_id, scope_id,
			 generation_id, evidence_source, reason, decided_at)
			VALUES ($1, 'd1', $2, $2, $3, $4, 'test', 'no-route', NOW())`,
			"purge-live-unroutable-"+scopeID, partition, scopeID, scopeID+"-gen-old"); err != nil {
			t.Fatalf("seed unroutable intent %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_scope_pass_state
			(scope_id, fencing_token, partial_evidence, partial_causes, partial_since, last_pass_at, updated_at)
			VALUES ($1, 1, true, '{evidence_budget}', NOW() - interval '2 days', NOW(), NOW())`, scopeID); err != nil {
			t.Fatalf("seed impact pass state %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO supply_chain_impact_write_admission
			(scope_id, generation_id, fencing_token, updated_at)
			VALUES ($1, $2, 1, NOW())`, scopeID, scopeID+"-gen-old"); err != nil {
			t.Fatalf("seed impact write admission %s: %v", scopeID, err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO collector_generation_dead_letters
			(generation_id, scope_id, collector_kind, source_system, scope_kind,
			 partition_key, trigger_kind, failure_class, failure_message, status,
			 first_dead_lettered_at, last_dead_lettered_at, updated_at)
			VALUES ($1, $2, 'git_collector', 'git', 'repository', $3, 'push',
			 'test', 'seeded', 'pending', NOW(), NOW(), NOW())`,
			scopeID+"-gen-old", scopeID, partition); err != nil {
			t.Fatalf("seed dead letter %s: %v", scopeID, err)
		}
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO content_files
		(repo_id, relative_path, content, content_hash, line_count, indexed_at)
		VALUES ($1, 'main.go', 'package main', 'hash-1', 1, NOW())`, partition); err != nil {
		t.Fatalf("seed content file: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO content_entities
		(entity_id, repo_id, relative_path, entity_type, entity_name,
		 start_line, end_line, source_cache, indexed_at)
		VALUES ('purge-live-e1', $1, 'main.go', 'func', 'main', 1, 1, '', NOW())`, partition); err != nil {
		t.Fatalf("seed content entity: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO content_file_references
		(repo_id, relative_path, reference_kind, reference_value, indexed_at)
		VALUES ($1, 'main.go', 'import', 'fmt', NOW())`, partition); err != nil {
		t.Fatalf("seed content reference: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO repository_refs
		(repo_id, ref_kind, name, head_sha, observed_at, indexed_at)
		VALUES ($1, 'branch', 'main', 'sha-1', NOW(), NOW())`, partition); err != nil {
		t.Fatalf("seed repository ref: %v", err)
	}
	seedPurgeLiveGrants(t, ctx, database, partition, scopeIDs[0])
	return scopeIDs
}

// seedPurgeLiveGrants writes one row in each of the four scope-FK grant
// tables for the repository, with the tenant/workspace/role parents they
// reference. The grants cascade with the scope delete; the parents stay.
func seedPurgeLiveGrants(t *testing.T, ctx context.Context, database *sql.DB, partition, scopeID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `INSERT INTO tenants
		(tenant_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ('purge-live-t', 'active', 'prh', NOW(), NOW())`); err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO workspaces
		(tenant_id, workspace_id, status, policy_revision_hash, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-w', 'active', 'prh', NOW(), NOW())`); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO tenant_scope_grants
		(tenant_id, workspace_id, scope_id, subject_class, grant_source,
		 policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-w', $1, 'user', 'test', 'prh', NOW(), NOW(), NOW())`, scopeID); err != nil {
		t.Fatalf("seed scope grant: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO tenant_repository_grants
		(tenant_id, workspace_id, repo_id, scope_id, subject_class, grant_source,
		 policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-w', $1, $2, 'user', 'test', 'prh', NOW(), NOW(), NOW())`,
		partition, scopeID); err != nil {
		t.Fatalf("seed repository grant: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO identity_roles
		(tenant_id, role_id, role_key_hash, status, policy_revision_hash, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-r', 'rkh', 'active', 'prh', NOW(), NOW())`); err != nil {
		t.Fatalf("seed role: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO identity_role_scope_targets
		(tenant_id, workspace_id, role_id, scope_id, status, grant_source,
		 policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-w', 'purge-live-r', $1, 'active', 'test', 'prh', NOW(), NOW(), NOW())`,
		scopeID); err != nil {
		t.Fatalf("seed role scope target: %v", err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO identity_role_repository_targets
		(tenant_id, workspace_id, role_id, repo_id, scope_id, status, grant_source,
		 policy_revision_hash, effective_at, created_at, updated_at)
		VALUES ('purge-live-t', 'purge-live-w', 'purge-live-r', $1, $2, 'active', 'test', 'prh', NOW(), NOW(), NOW())`,
		partition, scopeID); err != nil {
		t.Fatalf("seed role repository target: %v", err)
	}
}

// liveCount counts rows matching the predicate.
func liveCount(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := database.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("live count %q: %v", query, err)
	}
	return count
}
