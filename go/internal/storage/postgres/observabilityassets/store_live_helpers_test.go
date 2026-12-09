// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openObservabilityAssetsProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_OBSERVABILITY_ASSETS_STORE_PROOF_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if optIn == "" {
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget observability assets proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecObsSQL(ctx context.Context, t *testing.T, database *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedObservabilityScope(ctx context.Context, t *testing.T, database *sql.DB, scopeID, genID, activeGen string, observedAt time.Time) {
	t.Helper()
	mustExecObsSQL(ctx, t, database, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'observability', 'grafana', $1, 'grafana', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observedAt, activeGen)
	mustExecObsSQL(ctx, t, database, "supersede prior generations "+scopeID,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecObsSQL(ctx, t, database, "insert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, observedAt)
}

func explainObsJSON(ctx context.Context, t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, label, query string, args ...any,
) map[string]any {
	t.Helper()
	var raw json.RawMessage
	if err := q.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN failed: %v\nSQL: %s", label, err, query)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	if plan == nil {
		t.Fatalf("%s EXPLAIN JSON missing Plan", label)
	}
	execMs, _ := docs[0]["Execution Time"].(float64)
	t.Logf("PG EXPLAIN [%s]: exec_ms=%.3f root_node=%v", label, execMs, plan["Node Type"])
	return plan
}

func walkObsPlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkObsPlan(m, visit)
		}
	}
}

func assertObsUsesIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkObsPlan(plan, func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); idx != "" {
			seen = append(seen, idx)
			if slices.Contains(candidates, idx) {
				found = true
			}
		}
	})
	if !found {
		raw, _ := json.Marshal(plan)
		t.Errorf("%s used none of %v; seen=%v\nplan=%s", label, candidates, seen, raw)
	}
}

func assertObsNoSeqScan(t *testing.T, label string, plan map[string]any) {
	t.Helper()
	walkObsPlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == "observability_assets_current" {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans observability_assets_current: %s", label, raw)
		}
	})
}
