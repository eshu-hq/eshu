// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/vault/readmodel"
)

// seedVaultPlanRows fills vault_inventory_current with 20000 rows across 40
// scopes and all eight entity kinds.
func seedVaultPlanRows(t *testing.T, run func(string)) {
	t.Helper()
	run(`
WITH s AS (SELECT scope_id, row_number() OVER (ORDER BY scope_id) - 1 AS n FROM ingestion_scopes WHERE scope_id LIKE 'vault-plan-%')
INSERT INTO vault_inventory_current (scope_id, entity_kind, entity_key, generation_id, fencing_token, fact_id,
  vault_cluster_id, namespace, mount_path, role_name, policy_name, kv_path, capabilities, observed_at)
SELECT s.scope_id,
  (ARRAY['auth_mount','auth_role','acl_policy','secret_engine_mount','kv_metadata','identity_entity','identity_alias','identity_group'])[1 + g % 8],
  'key-' || g, 'gen-' || s.scope_id, 1, 'fact-' || g, 'cluster-' || s.n, 'ns-' || (g % 50),
  CASE WHEN g % 8 IN (0, 1, 3, 4) THEN 'mount-' || (g % 400) || '/' ELSE '' END,
  CASE WHEN g % 8 = 1 THEN 'role-' || g ELSE '' END,
  CASE WHEN g % 8 = 2 THEN 'policy-' || g ELSE '' END,
  CASE WHEN g % 8 = 4 THEN 'kv/path-' || g ELSE '' END,
  CASE WHEN g % 8 = 2 THEN ARRAY[(ARRAY['read','list','create','update','delete','sudo'])[1 + g % 6]] ELSE '{}'::text[] END,
  now()
FROM generate_series(1, 20000) AS g JOIN s ON s.n = g % 40`)
	run(`VACUUM ANALYZE vault_inventory_current`)
}

// TestLiveVaultInventoryPlans proves, under EXPLAIN (ANALYZE, BUFFERS) over
// 20000 rows across 40 scopes, that every statement Store.Replace issues is
// served by the primary key (the fenced upsert's conflict arbiter, the
// tombstone delete, and the snapshot prune) and that each of migration 501's
// six secondary indexes can serve its filter shape. The secondary-index cases
// disable sequential scans, so they prove usability, not planner preference;
// reader plan proofs at production cardinality land with the readers
// (eshu-hq/eshu#12264). The test fails when pg_indexes reports an index with
// no case here.
func TestLiveVaultInventoryPlans(t *testing.T) {
	ctx, db, _ := openLiveProofDB(t)
	for i := range 40 {
		scope := "vault-plan-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, liveT0)
	}
	seedVaultPlanRows(t, func(stmt string) { mustExecLive(ctx, t, db, stmt) })

	const pkey = "vault_inventory_current_pkey"
	readCases := map[string]string{
		"vault_inventory_current_cluster_namespace_kind_idx": `SELECT entity_key FROM vault_inventory_current WHERE vault_cluster_id = 'cluster-3' AND namespace = 'ns-3' AND entity_kind = 'secret_engine_mount'`,
		"vault_inventory_current_mount_path_idx":             `SELECT entity_key FROM vault_inventory_current WHERE mount_path = 'mount-8/' AND entity_kind = 'auth_mount'`,
		"vault_inventory_current_role_name_idx":              `SELECT entity_key FROM vault_inventory_current WHERE role_name = 'role-9'`,
		"vault_inventory_current_policy_name_idx":            `SELECT entity_key FROM vault_inventory_current WHERE policy_name = 'policy-10'`,
		"vault_inventory_current_kv_path_idx":                `SELECT entity_key FROM vault_inventory_current WHERE kv_path = 'kv/path-12'`,
		"vault_inventory_current_capabilities_gin_idx":       `SELECT entity_key FROM vault_inventory_current WHERE capabilities @> ARRAY['read']::text[]`,
	}
	rows, err := db.QueryContext(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = $1 ORDER BY indexname`, readmodel.Table)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		if _, ok := readCases[name]; !ok && name != pkey {
			t.Errorf("index %s has no plan case", name)
		}
	}
	_ = rows.Close()
	for name, query := range readCases {
		if indexes := explainIndexUsable(ctx, t, db, name, query); !slices.Contains(indexes, name) {
			t.Errorf("%s: plan indexes = %v, want %s", name, indexes, name)
		}
	}

	var scope string
	if err := db.QueryRowContext(ctx, `SELECT scope_id FROM vault_inventory_current ORDER BY scope_id LIMIT 1`).Scan(&scope); err != nil {
		t.Fatalf("pick plan scope: %v", err)
	}
	gen := "gen-" + scope
	fence := fenced.Fence{GenerationID: gen, Token: 2, ObservedAt: liveT0}
	e := liveEntry(gen, 2, liveT0, readmodel.KindACLPolicy, "key-2", "policy-2")
	row, err := readmodel.EntryRowForTest(readmodel.Write{ScopeID: scope, GenerationID: gen}, e)
	if err != nil {
		t.Fatalf("EntryRowForTest: %v", err)
	}
	_, arbiters, seq := explainPlan(ctx, t, db, "upsert", readmodel.UpsertSQLForTest(),
		fenced.TextColumns(readmodel.ColumnCountForTest(), [][]string{row})...)
	if !slices.Contains(arbiters, pkey) || seq {
		t.Fatalf("upsert arbiters = %v seqScan = %v, want %s and no seq scan", arbiters, seq, pkey)
	}
	cells := fence.Cells(gen)
	delArgs := append([]any{scope}, fenced.TextColumns(readmodel.KeyWidthForTest()+3,
		[][]string{{string(e.EntityKind), e.EntityKey, cells[0], cells[1], cells[2]}})...)
	indexes, _, seq := explainPlan(ctx, t, db, "tombstone delete", readmodel.DeleteSQLForTest(), delArgs...)
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("tombstone delete indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}
	indexes, _, seq = explainPlan(ctx, t, db, "snapshot prune", readmodel.PruneSnapshotSQLForTest,
		scope, cells[0], cells[1], cells[2], array.StringArray([]string{string(e.EntityKind)}), array.StringArray([]string{e.EntityKey}))
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("snapshot prune indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
	}

	// #12264 Wave 3 reader plan proofs with sequential scans ENABLED (proving
	// real planner preference at 20,000 rows across 40 scopes).
	readerCases := []struct {
		name      string
		query     string
		args      []any
		wantIndex string
	}{
		{
			name: "reader scope keyset page",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE scope_id = $1 AND (scope_id, entity_kind, entity_key) > ($2, $3, $4)
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $5`,
			args:      []any{scope, scope, "auth_mount", "key-10", 51},
			wantIndex: pkey,
		},
		{
			name: "reader cluster namespace kind",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE vault_cluster_id = $1 AND namespace = $2 AND entity_kind = $3
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $4`,
			args:      []any{"cluster-3", "ns-3", "secret_engine_mount", 51},
			wantIndex: "vault_inventory_current_cluster_namespace_kind_idx",
		},
		{
			name: "reader role_name",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE role_name <> '' AND role_name = $1
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $2`,
			args:      []any{"role-9", 51},
			wantIndex: "vault_inventory_current_role_name_idx",
		},
		{
			name: "reader policy_name",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE policy_name <> '' AND policy_name = $1
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $2`,
			args:      []any{"policy-10", 51},
			wantIndex: "vault_inventory_current_policy_name_idx",
		},
		{
			name: "reader kv_path",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE kv_path <> '' AND kv_path = $1
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $2`,
			args:      []any{"kv/path-12", 51},
			wantIndex: "vault_inventory_current_kv_path_idx",
		},
		{
			name: "reader capabilities gin",
			query: `SELECT scope_id, entity_kind, entity_key FROM vault_inventory_current
WHERE capabilities @> ARRAY[$1]::text[]
ORDER BY scope_id ASC, entity_kind ASC, entity_key ASC LIMIT $2`,
			args:      []any{"sudo", 51},
			wantIndex: "vault_inventory_current_capabilities_gin_idx",
		},
		{
			name: "reader scope-bound join key lookup",
			query: `SELECT role_name, mount_path, policy_name, kv_path FROM vault_inventory_current
WHERE scope_id = $1 AND entity_kind = $2 AND entity_key = $3`,
			args:      []any{scope, "auth_role", "key-9"},
			wantIndex: pkey,
		},
	}
	for _, tc := range readerCases {
		gotIndexes, _, gotSeq := explainPlan(ctx, t, db, tc.name, tc.query, tc.args...)
		if gotSeq || !slices.Contains(gotIndexes, tc.wantIndex) {
			t.Errorf("%s: indexes=%v seqScan=%v, want %s with no seq scan", tc.name, gotIndexes, gotSeq, tc.wantIndex)
		}
	}
}
