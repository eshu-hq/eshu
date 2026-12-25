// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestMain discards the bootstrap template databases the live proofs clone.
// Without the proof DSN no template is built and this is a no-op.
func TestMain(m *testing.M) {
	code := m.Run()
	if errs := postgresproof.DiscardBootstrapTemplates(); len(errs) > 0 {
		for _, err := range errs {
			fmt.Fprintf(os.Stderr, "discard bootstrap template: %v\n", err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

// openLiveProofDB opens a disposable clone of a bootstrapped template
// database. It skips unless ESHU_WORK_ITEMS_READ_MODEL_PROOF_DSN and
// ESHU_WORK_ITEMS_READ_MODEL_PROOF_DISPOSABLE=1 are set.
func openLiveProofDB(t *testing.T) (context.Context, *sql.DB, *readmodel.Store) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_WORK_ITEMS_READ_MODEL_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_WORK_ITEMS_READ_MODEL_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		if dsn, err = postgresproof.WithDatabase(dsn, "postgres"); err != nil {
			t.Fatalf("retarget work items proof DSN: %v", err)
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
VALUES ($1, 'jira_site', 'jira', $1, 'jira', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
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

// tableSnapshot returns every row of Table for scopeID as sorted JSON lines,
// excluding row_updated_at (the wall-clock time Eshu last wrote the row), so
// replay proofs compare full durable state. updated_at stays in the snapshot:
// on work_items_current it is the provider's issue update time, which is
// durable read-model content.
func tableSnapshot(ctx context.Context, t *testing.T, db *sql.DB, scopeID string) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx,
		`SELECT (to_jsonb(r) - 'row_updated_at')::text FROM `+readmodel.Table+` AS r WHERE r.scope_id = $1`, scopeID)
	if err != nil {
		t.Fatalf("snapshot %s: %v", readmodel.Table, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan %s snapshot: %v", readmodel.Table, err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s snapshot: %v", readmodel.Table, err)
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
