// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
)

const livePlanScopes = 40

// TestLiveGCPIAMBindingsWritePlans proves, under EXPLAIN (ANALYZE, BUFFERS)
// over 20000 rows across 40 scopes, that every statement Store.Replace issues
// against gcp_iam_bindings_current is served by its primary key: the fenced
// upsert's conflict arbiter, the tombstone delete, and the snapshot prune's
// scope scan. Migration 502 adds no secondary index, so the primary key is the
// only index the table has; the test also asserts that, so an added index
// gets a plan case of its own. The statements are the shipped ones
// (the unexported bindingsTable.UpsertSQL, bindingsTable.DeleteSQL, and pruneSnapshotSQL, reached through export_test.go), each
// run in a rolled-back transaction.
func TestLiveGCPIAMBindingsWritePlans(t *testing.T) {
	ctx, db, _ := openLiveProofDB(t)
	for i := range livePlanScopes {
		scope := "gcp-plan-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, liveT0)
	}
	mustExecLive(ctx, t, db, `
WITH s AS (SELECT scope_id, row_number() OVER (ORDER BY scope_id) - 1 AS n FROM ingestion_scopes WHERE scope_id LIKE 'gcp-plan-%')
INSERT INTO gcp_iam_bindings_current (scope_id, binding_key, generation_id, fencing_token, fact_id, full_resource_name,
  asset_type, project_id, role, condition_present, condition_fingerprint, etag_fingerprint, members, member_principals, observed_at)
SELECT s.scope_id, 'sha256:' || encode(sha256(convert_to('b' || g, 'UTF8')), 'hex'), 'gen-' || s.scope_id, 1, 'fact-' || g,
  '//storage.googleapis.com/bucket-' || (g % 5000), 'storage.googleapis.com/Bucket', 'proj-' || s.n,
  'roles/role-' || (g % 30), NULL, '', '', '[{"member_class":"serviceAccount","member_fingerprint":"fp"}]'::jsonb,
  ARRAY['serviceAccount:sa-' || (g % 300)], now()
FROM generate_series(1, 20000) AS g JOIN s ON s.n = g % 40`)
	mustExecLive(ctx, t, db, `VACUUM ANALYZE gcp_iam_bindings_current`)

	var indexNames []string
	rows, err := db.QueryContext(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = $1 ORDER BY indexname`, readmodel.Table)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		indexNames = append(indexNames, name)
	}
	_ = rows.Close()
	const pkey = "gcp_iam_bindings_current_pkey"
	if !slices.Equal(indexNames, []string{pkey}) {
		t.Fatalf("indexes = %v, want only %s; add a plan case for any new index", indexNames, pkey)
	}

	var scope string
	if err := db.QueryRowContext(ctx, `SELECT scope_id FROM gcp_iam_bindings_current ORDER BY scope_id LIMIT 1`).Scan(&scope); err != nil {
		t.Fatalf("pick plan scope: %v", err)
	}
	gen := "gen-" + scope
	fence := fenced.Fence{GenerationID: gen, Token: 2, ObservedAt: liveT0}
	b := liveBinding(gen, 2, liveT0, "//storage.googleapis.com/bucket-1", "roles/role-1", "fp-1")
	row, err := readmodel.BindingRowForTest(readmodel.Write{ScopeID: scope, GenerationID: gen}, b)
	if err != nil {
		t.Fatalf("bindingRow: %v", err)
	}

	_, arbiters, seq := explainPlan(ctx, t, db, "upsert", readmodel.UpsertSQLForTest(),
		fenced.TextColumns(readmodel.ColumnCountForTest(), [][]string{row})...)
	if !slices.Contains(arbiters, pkey) || seq {
		t.Fatalf("upsert arbiters = %v seqScan = %v, want %s and no seq scan", arbiters, seq, pkey)
	}

	cells := fence.Cells(gen)
	delArgs := append([]any{scope}, fenced.TextColumns(readmodel.KeyWidthForTest()+3,
		[][]string{{b.BindingKey, cells[0], cells[1], cells[2]}})...)
	indexes, _, seq := explainPlan(ctx, t, db, "tombstone delete", readmodel.DeleteSQLForTest(), delArgs...)
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("tombstone delete indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}

	indexes, _, seq = explainPlan(ctx, t, db, "snapshot prune", readmodel.PruneSnapshotSQLForTest,
		scope, cells[0], cells[1], cells[2], array.StringArray([]string{b.BindingKey}))
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("snapshot prune indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}
}
