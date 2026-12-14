// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

type capturingSQLQueryer struct {
	db        *sql.DB
	lastQuery string
	lastArgs  []any
}

func (c *capturingSQLQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.lastQuery = query
	c.lastArgs = append([]any(nil), args...)
	return c.db.QueryContext(ctx, query, args...)
}

// TestLiveWorkItemsPlans proves, under EXPLAIN (ANALYZE, BUFFERS) over 20000
// rows across 40 scopes, that both statements Store.Upsert issues are served
// by the primary key (the fenced upsert's conflict arbiter and the tombstone
// delete), that every secondary index in pg_indexes can serve its filter
// shape, and that the REAL production workitem.PostgresReadModelStore queries
// (unfiltered browse, cursor continuation, filtered lists, scoped access, and
// detail) execute cleanly and select their expected indexes with sequential
// scans ENABLED. The test fails when pg_indexes reports an index with no case.
func TestLiveWorkItemsPlans(t *testing.T) {
	ctx, db, _ := openLiveProofDB(t)
	for i := range 40 {
		scope := "jira-plan-" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		seedScope(ctx, t, db, scope, "gen-"+scope, "gen-"+scope, liveT0)
	}
	mustExecLive(ctx, t, db, `
WITH s AS (SELECT scope_id, row_number() OVER (ORDER BY scope_id) - 1 AS n FROM ingestion_scopes WHERE scope_id LIKE 'jira-plan-%')
INSERT INTO work_items_current (scope_id, provider, provider_work_item_id, work_item_key, generation_id, fencing_token,
  fact_id, project_key, issue_type, status, priority, summary, epic_key, sprint_name, sprint_state, labels, components,
  linked_repository_ids, updated_at, observed_at)
SELECT s.scope_id, 'jira', g::text, 'P' || (g % 200) || '-' || g, 'gen-' || s.scope_id, 1, 'fact-' || g,
  'P' || (g % 200), (ARRAY['Bug','Story','Task','Epic','Sub-task'])[1 + g % 5],
  (ARRAY['To Do','In Progress','In Review','Done'])[1 + g % 4], (ARRAY['Highest','High','Medium','Low'])[1 + g % 4],
  'summary word' || (g % 1000) || ' alpha' || (g % 97),
  CASE WHEN g % 3 = 0 THEN 'EPIC-' || (g % 300) ELSE '' END,
  CASE WHEN g % 2 = 0 THEN 'Sprint ' || (g % 60) ELSE '' END,
  CASE WHEN g % 2 = 0 THEN (ARRAY['active','closed','future'])[1 + g % 3] ELSE '' END,
  ARRAY['label-' || (g % 150)], ARRAY['comp-' || (g % 150)], ARRAY['repository:r_' || (g % 500)],
  CASE WHEN g <= 2 THEN NULL ELSE now() - (g || ' minutes')::interval END, now()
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
		"work_items_current_components_gin_idx":            `SELECT work_item_key FROM work_items_current WHERE components @> ARRAY['comp-3']::text[]`,
		"work_items_current_linked_repository_ids_gin_idx": `SELECT work_item_key FROM work_items_current WHERE linked_repository_ids @> ARRAY['repository:r_3']::text[]`,
		"work_items_current_external_links_gin":            `SELECT work_item_key FROM work_items_current WHERE external_links @> '[{"url_fingerprint":"fp-1"}]'::jsonb`,
		"work_items_current_summary_fts_idx":               `SELECT work_item_key FROM work_items_current WHERE to_tsvector('english'::regconfig, summary || ' ' || work_item_key) @@ plainto_tsquery('english', 'alpha5')`,
		"work_items_current_updated_browse_idx":            `SELECT work_item_key FROM work_items_current ORDER BY updated_at DESC, work_item_key ASC, scope_id ASC, provider ASC, provider_work_item_id ASC LIMIT 20`,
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

	// #12264 Wave 3 REAL production reader plan proofs with sequential scans
	// ENABLED: every case executes the production workitem.PostgresReadModelStore
	// method end-to-end and runs EXPLAIN on the exact captured SQL and args.
	capQ := &capturingSQLQueryer{db: db}
	prodStore := workitem.PostgresReadModelStore{DB: capQ}

	assertListPlan := func(name string, filter workitem.ListFilter, wantIndex string) []workitem.Item {
		t.Helper()
		got, err := prodStore.ListWorkItems(ctx, filter)
		if err != nil {
			t.Fatalf("%s: ListWorkItems error: %v", name, err)
		}
		if len(got) == 0 {
			t.Fatalf("%s: ListWorkItems returned 0 rows", name)
		}
		gotIndexes, _, gotSeq := explainPlan(ctx, t, db, name, capQ.lastQuery, capQ.lastArgs...)
		if gotSeq || !slices.Contains(gotIndexes, wantIndex) {
			t.Errorf("%s: indexes=%v seqScan=%v, want %s with no seq scan", name, gotIndexes, gotSeq, wantIndex)
		}
		return got
	}

	// Unfiltered browse starts with the 2 NULL updated_at rows (NULLS FIRST
	// matching migration 501/504 updated_at DESC indexes), then pages cleanly
	// across the NULL->non-NULL boundary and across non-NULL rows without gaps
	// or duplicates.
	page1 := assertListPlan("prod unfiltered browse page 1", workitem.ListFilter{Limit: 1}, "work_items_current_updated_browse_idx")
	if page1[0].UpdatedAt != nil {
		t.Fatalf("expected NULLS FIRST row on page 1, got updated_at=%v", page1[0].UpdatedAt)
	}
	page2 := assertListPlan("prod unfiltered browse cursor after NULL updated_at", workitem.ListFilter{
		After: &workitem.ListKeyset{
			UpdatedAt:          page1[0].UpdatedAt,
			WorkItemKey:        page1[0].WorkItemKey,
			ScopeID:            page1[0].ScopeID,
			Provider:           page1[0].Provider,
			ProviderWorkItemID: page1[0].ProviderWorkItemID,
		},
		Limit: 2,
	}, "work_items_current_updated_browse_idx")
	if len(page2) != 2 || page2[0].WorkItemKey == page1[0].WorkItemKey || page2[0].UpdatedAt != nil || page2[1].UpdatedAt == nil {
		t.Fatalf("cursor across NULL->non-NULL boundary failed: page1=%+v page2=%+v", page1[0], page2)
	}
	page3 := assertListPlan("prod unfiltered browse cursor after non-NULL updated_at", workitem.ListFilter{
		After: &workitem.ListKeyset{
			UpdatedAt:          page2[1].UpdatedAt,
			WorkItemKey:        page2[1].WorkItemKey,
			ScopeID:            page2[1].ScopeID,
			Provider:           page2[1].Provider,
			ProviderWorkItemID: page2[1].ProviderWorkItemID,
		},
		Limit: 5,
	}, "work_items_current_updated_browse_idx")
	if page3[0].UpdatedAt == nil || !page3[0].UpdatedAt.Before(*page2[1].UpdatedAt) {
		t.Fatalf("cursor after non-NULL row did not advance monotonically: prev=%v next=%v", page2[1].UpdatedAt, page3[0].UpdatedAt)
	}

	assertListPlan("prod project_key only", workitem.ListFilter{ProjectKey: "P7", Limit: 51}, "work_items_current_project_updated_idx")
	assertListPlan("prod project_key and status", workitem.ListFilter{ProjectKey: "P7", Status: "Done", Limit: 51}, "work_items_current_project_status_idx")
	assertListPlan("prod issue_type and status", workitem.ListFilter{IssueType: "Bug", Status: "Done", Limit: 51}, "work_items_current_issue_type_status_idx")
	assertListPlan("prod priority and status", workitem.ListFilter{Priority: "High", Status: "In Progress", Limit: 51}, "work_items_current_priority_status_idx")
	assertListPlan("prod epic_key", workitem.ListFilter{EpicKey: "EPIC-3", Limit: 51}, "work_items_current_epic_key_idx")
	assertListPlan("prod labels gin", workitem.ListFilter{Label: "label-3", Limit: 51}, "work_items_current_labels_gin_idx")
	assertListPlan("prod components gin", workitem.ListFilter{Component: "comp-3", Limit: 51}, "work_items_current_components_gin_idx")
	assertListPlan("prod scoped linked_repository_ids overlap gin", workitem.ListFilter{AllowedRepositoryIDs: []string{"repository:r_3"}, Limit: 51}, "work_items_current_linked_repository_ids_gin_idx")
	assertListPlan("prod full-text search", workitem.ListFilter{Query: "alpha5", Limit: 51}, "work_items_current_summary_fts_idx")

	detail, err := prodStore.GetWorkItemDetail(ctx, workitem.DetailFilter{WorkItemKey: "P5-205"})
	if err != nil || detail == nil || detail.WorkItemKey != "P5-205" {
		t.Fatalf("GetWorkItemDetail unscoped: detail=%+v err=%v", detail, err)
	}
	if gotIndexes, _, gotSeq := explainPlan(ctx, t, db, "prod detail by work_item_key", capQ.lastQuery, capQ.lastArgs...); gotSeq || !slices.Contains(gotIndexes, "work_items_current_work_item_key_idx") {
		t.Errorf("prod detail: indexes=%v seqScan=%v", gotIndexes, gotSeq)
	}

	scopedDetail, err := prodStore.GetWorkItemDetail(ctx, workitem.DetailFilter{
		WorkItemKey:          "P5-205",
		AllowedRepositoryIDs: []string{"repository:r_205"},
	})
	if err != nil || scopedDetail == nil || scopedDetail.WorkItemKey != "P5-205" {
		t.Fatalf("GetWorkItemDetail scoped: detail=%+v err=%v", scopedDetail, err)
	}
	if gotIndexes, _, gotSeq := explainPlan(ctx, t, db, "prod scoped detail by work_item_key", capQ.lastQuery, capQ.lastArgs...); gotSeq || !slices.Contains(gotIndexes, "work_items_current_work_item_key_idx") {
		t.Errorf("prod scoped detail: indexes=%v seqScan=%v", gotIndexes, gotSeq)
	}
}
