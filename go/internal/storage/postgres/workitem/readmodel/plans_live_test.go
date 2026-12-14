// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

// TestLiveWorkItemsPlans proves, under EXPLAIN (ANALYZE, BUFFERS) over 20000
// rows across 40 scopes, that both statements Store.Upsert issues are served
// by the primary key (the fenced upsert's conflict arbiter and the tombstone
// delete) and that each of migration 501's ten secondary indexes can serve its
// filter shape. The secondary-index cases disable sequential scans, so they
// prove usability, not planner preference; reader plan proofs at production
// cardinality land with the readers (eshu-hq/eshu#12264). The test fails when
// pg_indexes reports an index with no case here.
func TestLiveWorkItemsPlans(t *testing.T) {
	ctx, db, _ := openLiveProofDB(t)
	for i := range 40 {
		scope := "jira-plan-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, liveT0)
	}
	mustExecLive(ctx, t, db, `
WITH s AS (SELECT scope_id, row_number() OVER (ORDER BY scope_id) - 1 AS n FROM ingestion_scopes WHERE scope_id LIKE 'jira-plan-%')
INSERT INTO work_items_current (scope_id, provider, provider_work_item_id, work_item_key, generation_id, fencing_token,
  fact_id, project_key, issue_type, status, priority, summary, epic_key, sprint_name, sprint_state, labels,
  linked_repository_ids, external_links, updated_at, observed_at)
SELECT s.scope_id, 'jira', g::text, 'P' || (g % 200) || '-' || g, 'gen-' || s.scope_id, 1, 'fact-' || g,
  'P' || (g % 200), (ARRAY['Bug','Story','Task','Epic','Sub-task'])[1 + g % 5],
  (ARRAY['To Do','In Progress','In Review','Done'])[1 + g % 4], (ARRAY['Highest','High','Medium','Low'])[1 + g % 4],
  'summary word' || (g % 1000) || ' alpha' || (g % 97),
  CASE WHEN g % 3 = 0 THEN 'EPIC-' || (g % 300) ELSE '' END,
  CASE WHEN g % 2 = 0 THEN 'Sprint ' || (g % 60) ELSE '' END,
  CASE WHEN g % 2 = 0 THEN (ARRAY['active','closed','future'])[1 + g % 3] ELSE '' END,
  ARRAY['label-' || (g % 150)], ARRAY['repository:r_' || (g % 500)],
  jsonb_build_array(jsonb_build_object('url_fingerprint', 'fp-' || (g % 500))),
  now() - (g || ' minutes')::interval, now()
FROM generate_series(1, 20000) AS g JOIN s ON s.n = g % 40`)
	mustExecLive(ctx, t, db, `VACUUM ANALYZE work_items_current`)

	const pkey = "work_items_current_pkey"
	readCases := map[string]string{
		"work_items_current_work_item_key_idx":             `SELECT scope_id FROM work_items_current WHERE work_item_key = 'P5-205'`,
		"work_items_current_project_updated_idx":           `SELECT work_item_key FROM work_items_current WHERE project_key = 'P7' ORDER BY updated_at DESC LIMIT 20`,
		"work_items_current_project_status_idx":            `SELECT work_item_key FROM work_items_current WHERE project_key = 'P7' AND status = 'In Review' ORDER BY updated_at DESC LIMIT 20`,
		"work_items_current_issue_type_status_idx":         `SELECT work_item_key FROM work_items_current WHERE issue_type = 'Bug' AND status = 'Done' ORDER BY updated_at DESC LIMIT 20`,
		"work_items_current_priority_status_idx":           `SELECT work_item_key FROM work_items_current WHERE priority = 'High' AND status = 'In Progress' ORDER BY updated_at DESC LIMIT 20`,
		"work_items_current_epic_key_idx":                  `SELECT work_item_key FROM work_items_current WHERE epic_key = 'EPIC-3'`,
		"work_items_current_sprint_idx":                    `SELECT work_item_key FROM work_items_current WHERE sprint_name = 'Sprint 4' AND sprint_state = 'closed'`,
		"work_items_current_labels_gin_idx":                `SELECT work_item_key FROM work_items_current WHERE labels @> ARRAY['label-3']::text[]`,
		"work_items_current_linked_repository_ids_gin_idx": `SELECT work_item_key FROM work_items_current WHERE linked_repository_ids @> ARRAY['repository:r_3']::text[]`,
		"work_items_current_external_links_gin":            `SELECT work_item_key FROM work_items_current WHERE external_links @> '[{"url_fingerprint":"fp-1"}]'::jsonb`,
		"work_items_current_summary_fts_idx":               `SELECT work_item_key FROM work_items_current WHERE to_tsvector('english'::regconfig, summary || ' ' || work_item_key) @@ plainto_tsquery('english', 'alpha5')`,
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
	if err := db.QueryRowContext(ctx, `SELECT scope_id FROM work_items_current ORDER BY scope_id LIMIT 1`).Scan(&scope); err != nil {
		t.Fatalf("pick plan scope: %v", err)
	}
	gen := "gen-" + scope
	fence := fenced.Fence{GenerationID: gen, Token: 2, ObservedAt: liveT0}
	item := liveItem(gen, 2, liveT0, "40", "P40-40", "Done")
	row, err := readmodel.ItemRowForTest(readmodel.Write{ScopeID: scope, GenerationID: gen}, item)
	if err != nil {
		t.Fatalf("ItemRowForTest: %v", err)
	}
	_, arbiters, seq := explainPlan(ctx, t, db, "upsert", readmodel.UpsertSQLForTest(),
		fenced.TextColumns(readmodel.ColumnCountForTest(), [][]string{row})...)
	if !slices.Contains(arbiters, pkey) || seq {
		t.Fatalf("upsert arbiters = %v seqScan = %v, want %s and no seq scan", arbiters, seq, pkey)
	}
	cells := fence.Cells(gen)
	delArgs := append([]any{scope}, fenced.TextColumns(readmodel.KeyWidthForTest()+3,
		[][]string{{item.Provider, item.ProviderWorkItemID, cells[0], cells[1], cells[2]}})...)
	indexes, _, seq := explainPlan(ctx, t, db, "tombstone delete", readmodel.DeleteSQLForTest(), delArgs...)
	if !slices.Contains(indexes, pkey) || seq {
		t.Fatalf("tombstone delete indexes = %v seqScan = %v, want %s and no seq scan", indexes, seq, pkey)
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
			name: "reader detail by work_item_key",
			query: `SELECT scope_id, work_item_key FROM work_items_current
WHERE work_item_key = $1
ORDER BY updated_at DESC NULLS LAST, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT 1`,
			args:      []any{"P5-205"},
			wantIndex: "work_items_current_work_item_key_idx",
		},
		{
			name: "reader scoped detail by work_item_key",
			query: `SELECT scope_id, work_item_key FROM work_items_current
WHERE work_item_key = $1 AND linked_repository_ids && $2::text[]
ORDER BY updated_at DESC NULLS LAST, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT 1`,
			args:      []any{"P5-205", `{"repository:r_205"}`},
			wantIndex: "work_items_current_work_item_key_idx",
		},
		{
			name: "reader project and status",
			query: `SELECT work_item_key FROM work_items_current
WHERE project_key <> '' AND project_key = $1 AND status = $2
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT $3`,
			args:      []any{"P7", "In Review", 51},
			wantIndex: "work_items_current_project_status_idx",
		},
		{
			name: "reader epic_key",
			query: `SELECT work_item_key FROM work_items_current
WHERE epic_key <> '' AND epic_key = $1
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT $2`,
			args:      []any{"EPIC-3", 51},
			wantIndex: "work_items_current_epic_key_idx",
		},
		{
			name: "reader labels gin",
			query: `SELECT work_item_key FROM work_items_current
WHERE labels @> ARRAY[$1]::text[]
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT $2`,
			args:      []any{"label-3", 51},
			wantIndex: "work_items_current_labels_gin_idx",
		},
		{
			name: "reader scoped linked_repository_ids overlap gin",
			query: `SELECT work_item_key FROM work_items_current
WHERE linked_repository_ids && $1::text[]
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT $2`,
			args:      []any{`{"repository:r_3"}`, 51},
			wantIndex: "work_items_current_linked_repository_ids_gin_idx",
		},
		{
			name: "reader full-text search websearch_to_tsquery",
			query: `SELECT work_item_key FROM work_items_current
WHERE to_tsvector('english'::regconfig, summary || ' ' || work_item_key) @@ websearch_to_tsquery('english'::regconfig, $1)
ORDER BY updated_at DESC NULLS LAST, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC
LIMIT $2`,
			args:      []any{"alpha5", 51},
			wantIndex: "work_items_current_summary_fts_idx",
		},
	}
	for _, tc := range readerCases {
		gotIndexes, _, gotSeq := explainPlan(ctx, t, db, tc.name, tc.query, tc.args...)
		if gotSeq || !slices.Contains(gotIndexes, tc.wantIndex) {
			t.Errorf("%s: indexes=%v seqScan=%v, want %s with no seq scan", tc.name, gotIndexes, gotSeq, tc.wantIndex)
		}
	}
}
