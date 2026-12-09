// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes_test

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

// openKubernetesObjectsProofDB opens a disposable clone of a bootstrapped
// template database. It skips unless ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN
// and ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE=1 are set.
func openKubernetesObjectsProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_KUBERNETES_LIVE_OBJECTS_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget kubernetes objects proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecK8sSQL(ctx context.Context, t *testing.T, db *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

// seedClusterScope upserts a cluster scope with activeGen (empty = NULL) and
// a scope generation genID observed at observedAt.
func seedClusterScope(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID, activeGen string, observedAt time.Time) {
	t.Helper()
	mustExecK8sSQL(ctx, t, db, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cluster', 'kubernetes', $1, 'kubernetes_live', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observedAt, activeGen)
	// One active generation per scope (scope_generations_active_scope_idx).
	mustExecK8sSQL(ctx, t, db, "supersede prior generations "+scopeID,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecK8sSQL(ctx, t, db, "insert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, observedAt)
}

func setActiveGeneration(ctx context.Context, t *testing.T, db *sql.DB, scopeID, activeGen string) {
	t.Helper()
	mustExecK8sSQL(ctx, t, db, "set active generation "+scopeID,
		`UPDATE ingestion_scopes SET active_generation_id = NULLIF($2, '') WHERE scope_id = $1`, scopeID, activeGen)
}

// storedRow is the subset of a stored row the proofs assert on.
type storedRow struct {
	ScopeID, GenerationID string
	FencingToken          int64
	Kind, Name            string
	DesiredReplicas       sql.NullInt64
	Labels, Summary       string
	ImageRefs             string
	ObservedAt            time.Time
}

func readRows(ctx context.Context, t *testing.T, db *sql.DB, clusterID string) map[string]storedRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, `
SELECT object_id, scope_id, generation_id, fencing_token, kind, name, desired_replicas,
       labels::text, metadata_summary::text, array_to_string(image_refs, ','), observed_at
FROM kubernetes_live_objects_current
WHERE cluster_id = $1`, clusterID)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]storedRow{}
	for rows.Next() {
		var id string
		var r storedRow
		if err := rows.Scan(&id, &r.ScopeID, &r.GenerationID, &r.FencingToken, &r.Kind, &r.Name, &r.DesiredReplicas,
			&r.Labels, &r.Summary, &r.ImageRefs, &r.ObservedAt); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		out[id] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate rows: %v", err)
	}
	return out
}

func sortedKeys(m map[string]storedRow) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func explainK8sJSON(ctx context.Context, t *testing.T, q interface {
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

func walkPlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkPlan(m, visit)
		}
	}
}

func assertUsesIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkPlan(plan, func(node map[string]any) {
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

func assertNoSeqScan(t *testing.T, label string, plan map[string]any) {
	t.Helper()
	walkPlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == "kubernetes_live_objects_current" {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans kubernetes_live_objects_current: %s", label, raw)
		}
	})
}
