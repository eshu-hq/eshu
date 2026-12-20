// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// openReadModelProofDB opens a disposable clone of a bootstrapped template
// database. It skips unless ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN and
// ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE=1 are set.
func openReadModelProofDB(t *testing.T) (context.Context, *sql.DB, *readmodel.Store) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_SUPPLY_CHAIN_READ_MODELS_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		if dsn, err = postgresproof.WithDatabase(dsn, "postgres"); err != nil {
			t.Fatalf("retarget supply-chain read model proof DSN: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	ctx, db := postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
	return ctx, db, readmodel.NewStore(postgres.SQLDB{DB: db})
}

func mustExecLive(ctx context.Context, t *testing.T, db *sql.DB, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("exec %q: %v", stmt, err)
	}
}

// seedScope upserts a scope whose active generation is activeGen (empty =
// NULL) and records generation genID.
func seedScope(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID, activeGen string, observed time.Time) {
	t.Helper()
	mustExecLive(ctx, t, db, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'github', $1, 'supply_chain', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observed, activeGen)
	mustExecLive(ctx, t, db,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecLive(ctx, t, db, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`, genID, scopeID, observed)
}

// tableSnapshot returns every row of table for scopeID as sorted JSON lines,
// excluding updated_at, so replay proofs compare full durable state.
func tableSnapshot(ctx context.Context, t *testing.T, db *sql.DB, table, scopeID string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT (to_jsonb(r) - 'updated_at')::text FROM `+table+` AS r WHERE r.scope_id = $1`, scopeID)
	if err != nil {
		t.Fatalf("snapshot %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan %s snapshot: %v", table, err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s snapshot: %v", table, err)
	}
	sort.Strings(out)
	return out
}

// rowField decodes one column of one snapshot line.
func rowField(t *testing.T, line, field string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("decode snapshot line: %v", err)
	}
	return m[field]
}

func countRows(ctx context.Context, t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

func fence(token int64, observed time.Time) readmodel.Fence {
	return readmodel.Fence{Token: token, ObservedAt: observed}
}

func stampedCodeAlertFact(scopeID, genID, alertKey, state string, truncated bool, observed time.Time, reasons ...string) facts.Envelope {
	payload := map[string]any{
		"repository_id": "repository:r_1", "rule_id": "js/xss", "provider": "github_code_scanning",
		"provider_alert_id": alertKey, "provider_state": "open", "severity": "high",
		"source_freshness": "active", "collection_coverage_state": state, "collection_truncated": truncated,
		"collection_pages_fetched": int64(2), "collection_state_filter": "all",
	}
	if len(reasons) > 0 {
		payload["source_freshness"] = "partial"
		payload["collection_incomplete_reasons"] = reasons
	}
	return facts.Envelope{
		FactID: "f-code-" + genID + "-" + alertKey, ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertCodeScanningAlertFactKind, StableFactKey: "code:" + alertKey,
		FencingToken: 1, ObservedAt: observed, Payload: payload,
	}
}

func stampedSecretAlertFact(scopeID, genID, alertKey, state string, truncated bool, observed time.Time, extra map[string]any) facts.Envelope {
	payload := map[string]any{
		"repository_id": "repository:r_1", "secret_type": "github_personal_access_token", "provider": "github_secret_scanning",
		"provider_alert_id": alertKey, "provider_state": "open", "validity": "active",
		"source_freshness": "active", "collection_coverage_state": state, "collection_truncated": truncated,
		"collection_pages_fetched": int64(1), "collection_state_filter": "all",
	}
	for k, v := range extra {
		payload[k] = v
	}
	return facts.Envelope{
		FactID: "f-secret-" + genID + "-" + alertKey, ScopeID: scopeID, GenerationID: genID,
		FactKind: facts.SecurityAlertSecretScanningAlertFactKind, StableFactKey: "secret:" + alertKey,
		FencingToken: 1, ObservedAt: observed, Payload: payload,
	}
}
