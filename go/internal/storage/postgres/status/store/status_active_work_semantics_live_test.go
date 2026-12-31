// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store_test

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/queue"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// statusSemanticsAsOf is the fixed status clock for the #6794 semantics
// fixture; every seeded timestamp is relative to it.
var statusSemanticsAsOf = time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

// TestStatusActiveWorkQueriesPreserveSemantics is the #6794 output-parity
// proof for the status queries that embed pgshared.ActiveFactWorkItemsCTE and for the
// shared-projection half of domainBacklogQuery. The expected rows are derived
// by hand from the fixture intent below (not from a frozen copy of any SQL),
// and apart from the lease-only phantom count below it passes unmodified on
// the pre-#6794 query shapes, so it pins the observable contract across the
// rewrite:
//
//   - unleased reducer and projector rows on an older generation than the
//     scope's active generation are hidden (older ingested_at, or equal
//     ingested_at with a smaller generation_id); claimed, succeeded, and
//     non-reducer/non-projector rows on that older generation stay visible;
//   - scopes with no active pointer, a pointer to a missing generation, or a
//     pointer to another scope's generation, and generations newer than the
//     active one keep their rows;
//   - shared projection domains appear only with pending intents or a live
//     lease; a live-lease domain with no intent rows at all reports zero
//     outstanding intents. The pre-#6794 LEFT JOIN counted its null-extended
//     row as one phantom pending intent; #6794 fixes that on purpose.
//
// Skipped unless ESHU_POSTGRES_DSN names a disposable Postgres.
func TestStatusActiveWorkQueriesPreserveSemantics(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #6794 status semantics proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	seedStatusSemanticsFixture(ctx, t, conn)

	cases := []struct {
		name  string
		query string
		args  []any
		want  []string
	}{
		{
			name:  "stage counts",
			query: stageCountsQuery,
			// reducer|succeeded counts 2: the fixture's w-old-succeeded plus
			// the standing eshu:global code_value_flow_refresh singleton
			// migration 115 seeds on every migrated database. w-projector-old
			// on superseded g-old is excluded (#13681).
			want: []string{
				"reducer|claimed|2",
				"reducer|failed|1",
				"reducer|pending|4",
				"reducer|retrying|1",
				"reducer|succeeded|2",
				"reducer|superseded|1",
			},
		},
		{
			name:  "queue snapshot",
			query: queueSnapshotQuery,
			args:  []any{statusSemanticsAsOf},
			// total counts every row, hidden stale rows included. The
			// bootstrap records the 096 provenance upgrade marker, and
			// migration 115 adds the one standing succeeded refresh row; this fixture also adds one superseded
			// row (total 15, succeeded 2; w-projector-old excluded from outstanding/pending).
			want: []string{"15|7|4|2|1|2|0|1|true|0|1800|1"},
		},
		{
			name:  "domain backlog",
			query: domainBacklogQuery,
			args:  []any{statusSemanticsAsOf},
			want: []string{
				"done|3|1|0|0|0|10800",
				"shared|2|0|0|0|0|7200",
				"expired|1|0|0|0|0|14400",
				"d2|1|0|1|0|0|1800",
				"d3|1|0|0|0|1|1800",
				"d4|1|0|0|0|0|1800",
				"d5|1|1|0|0|0|1800",
				"dforeign|1|0|0|0|0|1800",
				"completedlease|0|1|0|0|0|0",
				"leaseonly|0|1|0|0|0|0",
			},
		},
		{
			name:  "latest queue failure",
			query: latestQueueFailureQuery,
			want:  []string{"w-tie-c"},
		},
		{
			name:  "conflict blockages",
			query: reducerConflictBlockageQuery,
			args:  []any{statusSemanticsAsOf},
			// w-old-pending shares the fenced conflict key but is a hidden
			// stale row, so domain "done" must not appear.
			want: []string{"reducer|d4|cd|k|d5|1|1800"},
		},
	}
	for _, tc := range cases {
		got := statusSemanticsRows(ctx, t, conn, tc.query, tc.args...)
		if tc.name == "latest queue failure" {
			got = statusSemanticsWorkItemIDs(got)
		}
		if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s rows:\n got: %q\nwant: %q", tc.name, got, tc.want)
		}
	}
}

// TestStatusOldestOutstandingAgeMeasuresFromReopen is the #9292 regression:
// the status backlog, the queue snapshot, and the queue observer report how
// long outstanding work has waited since it last became outstanding
// (COALESCE(reopened_at, created_at)), not since its first creation. A reducer
// row reopened five minutes ago reads five minutes, not the 115 hours since it
// was created. The fixture and checks are in
// status_active_proof_helpers_test.go.
func TestStatusOldestOutstandingAgeMeasuresFromReopen(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #9292 reopened backlog age proof")
	}
	ctx := context.Background()
	runReopenedBacklogAgeProof(ctx, t, openStatusSemanticsSchema(ctx, t, dsn))
}

// TestActiveWorkSummaryMatchesStandaloneReads is the #6794 dedupe
// differential: on the semantics fixture, the single store.ActiveWorkSummaryQuery
// round trip must decode to exactly what the five pre-#6794 standalone reads
// (kept as a test oracle) return.
func TestActiveWorkSummaryMatchesStandaloneReads(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #6794 active work summary differential")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	seedStatusSemanticsFixture(ctx, t, conn)
	seedActiveWorkDifferentialExtras(ctx, t, conn)
	queryer := sqlConnQueryer{conn: conn}

	summary, err := store.ReadActiveWorkSummary(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("readActiveWorkSummary() error = %v", err)
	}
	stageCounts, err := listStageCounts(ctx, queryer)
	if err != nil {
		t.Fatalf("standalone stage counts: %v", err)
	}
	backlogs, err := listDomainBacklogs(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("standalone domain backlog: %v", err)
	}
	queue, err := readQueueSnapshot(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("standalone queue snapshot: %v", err)
	}
	blockages, err := listReducerConflictBlockages(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("standalone blockages: %v", err)
	}
	failure, err := readLatestQueueFailure(ctx, queryer)
	if err != nil {
		t.Fatalf("standalone latest failure: %v", err)
	}
	for name, pair := range map[string][2]any{
		"stage counts":   {summary.StageCounts, stageCounts},
		"domain backlog": {summary.DomainBacklogs, backlogs},
		"queue snapshot": {summary.Queue, queue},
		"blockages":      {summary.Blockages, blockages},
		"latest failure": {summary.LatestFailure, failure},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Errorf("%s:\n summary:    %#v\n standalone: %#v", name, pair[0], pair[1])
		}
	}
	if len(summary.DomainBacklogs) == 0 || summary.LatestFailure == nil {
		t.Fatalf("fixture must exercise every section: %#v", summary)
	}
	// The extras seed more fenced conflict keys than the blockage limit, with
	// age ties, and several failure candidates with an updated_at tie, so a
	// changed limit or ordering in the summary cannot pass by coincidence.
	if got, want := len(summary.Blockages), store.ReducerConflictBlockageLimit; got != want {
		t.Fatalf("blockage rows = %d, want the %d-row limit to truncate", got, want)
	}
	if got, want := summary.LatestFailure.WorkItemID, "w-fail-tie-a"; got != want {
		t.Fatalf("latest failure = %q, want %q (updated_at tie broken by work_item_id)", got, want)
	}
}

// TestActiveFactWorkItemsFormsSelectTheSameRows keeps the materialized
// pgshared.ActiveFactWorkItemsCTE and the per-row pgshared.ActiveFactWorkItemsPerRowCTE (used by
// the drain EXISTS) in step: on the semantics fixture, which covers every
// stale-generation branch, both must select exactly the same work items.
func TestActiveFactWorkItemsFormsSelectTheSameRows(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #6794 active work form parity proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	seedStatusSemanticsFixture(ctx, t, conn)
	seedActiveWorkDifferentialExtras(ctx, t, conn)

	selectIDs := func(cte string) []string {
		return statusSemanticsRows(ctx, t, conn,
			"WITH "+cte+" SELECT work_item_id FROM active_fact_work_items ORDER BY work_item_id")
	}
	materialized := selectIDs(pgshared.ActiveFactWorkItemsCTE)
	perRow := selectIDs(pgshared.ActiveFactWorkItemsPerRowCTE)
	if strings.Join(materialized, ",") != strings.Join(perRow, ",") {
		t.Fatalf("active work forms disagree:\n materialized: %v\n per-row:      %v", materialized, perRow)
	}
	if len(materialized) == 0 {
		t.Fatal("fixture selected no active work items")
	}
	for _, hidden := range []string{"w-old-pending", "w-old-dead", "w-projector-old", "w-tie-a"} {
		for _, id := range materialized {
			if id == hidden {
				t.Fatalf("stale unleased row %s must be hidden by both forms", hidden)
			}
		}
	}
}

// TestActiveWorkSummaryDropsTerminalTextFromMaterializedRows exercises the
// production summary CTE against the status fixture. In the grouped branch
// terminal rows contribute to counts through the grouped history CTEs
// (#7009) but never enter the materialized detail CTE; in the detail branch,
// or were the status filter widened, they enter it and the conditional
// projection still keeps their consumer-only text out.
func TestActiveWorkSummaryDropsTerminalTextFromMaterializedRows(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the active work projection proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the active work projection proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	seedStatusSemanticsFixture(ctx, t, conn)
	asOf := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)

	grouped, err := activeWorkSummaryForcedGate(store.ActiveWorkSummaryQuery, activeWorkForceGrouped)
	if err != nil {
		t.Fatalf("forced grouped render: %v", err)
	}
	detail, err := activeWorkSummaryForcedGate(store.ActiveWorkSummaryQuery, activeWorkForceDetail)
	if err != nil {
		t.Fatalf("forced detail render: %v", err)
	}
	derive := func(query string) string {
		prefix, _, ok := strings.Cut(query, "\n),\nfact_work_status_groups AS MATERIALIZED (")
		if !ok || !strings.HasPrefix(prefix, "\nWITH fact_work_summary_mode AS MATERIALIZED (") ||
			!strings.Contains(prefix, store.ActiveWorkSummaryScopeStateCTEs) {
			t.Fatal("could not derive active work CTE from production summary query")
		}
		return prefix
	}
	prefix, detailPrefix := derive(grouped), derive(detail)
	tail := `
)
SELECT COUNT(*) FILTER (WHERE status = 'succeeded'),
       COUNT(*) FILTER (WHERE status = 'superseded'),
       COUNT(*) FILTER (WHERE status IN ('succeeded', 'superseded')
         AND (work_item_id IS NOT NULL OR scope_id IS NOT NULL
           OR generation_id IS NOT NULL OR domain IS NOT NULL
           OR conflict_domain IS NOT NULL OR conflict_key IS NOT NULL))
FROM active_fact_work_items`
	if rows := statusSemanticsRows(ctx, t, conn, prefix+tail, asOf); len(rows) != 1 || rows[0] != "0|0|0" {
		t.Fatalf("grouped branch: succeeded, superseded, and wide terminal rows = %v, want [0|0|0]", rows)
	}
	if rows := statusSemanticsRows(ctx, t, conn, detailPrefix+tail, asOf); len(rows) != 1 || rows[0] != "2|1|0" {
		t.Fatalf("detail branch: succeeded, superseded, and wide terminal rows = %v, want [2|1|0]", rows)
	}
	historyTail := `
),
` + store.ActiveWorkSummaryHistoryCTEs + `
SELECT COALESCE(SUM(row_count) FILTER (WHERE status = 'succeeded'), 0),
       COALESCE(SUM(row_count) FILTER (WHERE status = 'superseded'), 0)
FROM fact_work_history_counts`
	if rows := statusSemanticsRows(ctx, t, conn, prefix+historyTail, asOf); len(rows) != 1 || rows[0] != "2|1" {
		t.Fatalf("grouped succeeded and superseded history = %v, want [2|1]", rows)
	}
	unfiltered := strings.Replace(prefix, store.ActiveWorkSummaryWorkInput, "FROM (SELECT * FROM fact_work_items OFFSET 0) AS work", 1)
	if unfiltered == prefix {
		t.Fatal("seeded unfiltered work input did not change production CTE")
	}
	if rows := statusSemanticsRows(ctx, t, conn, unfiltered+tail, asOf); len(rows) != 1 || rows[0] != "2|1|0" {
		t.Fatalf("seeded unfiltered work input = %v, want [2|1|0]", rows)
	}
	conditionalID := "CASE WHEN work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter') THEN work.work_item_id END AS work_item_id"
	unconditional := strings.Replace(unfiltered, conditionalID, "work.work_item_id AS work_item_id", 1)
	if unconditional == unfiltered {
		t.Fatal("seeded unconditional identity projection did not change production CTE")
	}
	if rows := statusSemanticsRows(ctx, t, conn, unconditional+tail, asOf); len(rows) != 1 || rows[0] != "2|1|3" {
		t.Fatalf("seeded unconditional identity projection = %v, want [2|1|3]", rows)
	}
}

// TestActiveWorkSummaryMatchesPreHistoryGroupsOracle is the #7009 grouped
// history differential: on every edge case ported from the C3 shim fixture,
// the S5 live-share states (0.1%, 20%, 50%, 80%, 100%, and 80% behind stale
// statistics), and the #6794 semantics fixture, the shipped summary query,
// its forced-grouped render, and its forced-detail render each run in one
// statement with the pre-change oracle (rendered from origin/main 9bcca588f)
// and must return identical section rows. Each case also checks the mode row
// and hand-derived values on the shipped query.
func TestActiveWorkSummaryMatchesPreHistoryGroupsOracle(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the #7009 grouped history proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the #7009 grouped history differential")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	for _, tc := range append(historyEdgeCases(), historyFixtureCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			resetHistoryCase(ctx, t, conn)
			tc.seed(ctx, t, conn)
			checkGateBranches(ctx, t, conn, tc)
			checkHistoryExpectations(ctx, t, conn, tc.asOf, tc.expect)
		})
	}
}

// TestActiveWorkSummaryOracleCatchesSeededHistoryMutations is the positive
// control for that differential: each seeded violation of a grouped-history
// guard, applied to the forced-grouped render so the grouped path runs on
// every case, must differ from the oracle on at least one case.
func TestActiveWorkSummaryOracleCatchesSeededHistoryMutations(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the #7009 grouped history proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the #7009 grouped history mutation controls")
	}
	grouped, err := activeWorkSummaryForcedGate(store.ActiveWorkSummaryQuery, activeWorkForceGrouped)
	if err != nil {
		t.Fatalf("forced grouped render: %v", err)
	}
	mutants := historySummaryMutants()
	mutated := make([]string, len(mutants))
	for i, m := range mutants {
		mutated[i] = m.apply(t, grouped)
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	caught := make(map[string][]string, len(mutants))
	for _, tc := range append(historyEdgeCases(), historyFixtureCases()...) {
		resetHistoryCase(ctx, t, conn)
		tc.seed(ctx, t, conn)
		for i, m := range mutants {
			if diff := diffAgainstOracle(ctx, t, conn, mutated[i], tc.asOf); !diff.equal() {
				caught[m.name] = append(caught[m.name], tc.name)
			}
		}
	}
	for _, m := range mutants {
		if len(caught[m.name]) == 0 {
			t.Errorf("seeded mutation %q matched the oracle on every case", m.name)
			continue
		}
		t.Logf("%s: caught by %s", m.name, strings.Join(caught[m.name], ", "))
	}
}

// TestActiveWorkSummaryGateMutationsAgainstOracle runs the S5 gate mutations
// (ruling D5.6) on the shipped render across every differential case:
// dropping the history NOT IN (six) predicate and a NULL grouped flag must
// differ from the oracle somewhere, and a NULL stats subquery (which the
// COALESCE turns into the grouped branch) must equal it everywhere.
func TestActiveWorkSummaryGateMutationsAgainstOracle(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the #7009 gate mutation proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the #7009 gate mutation controls")
	}
	mutants := activeWorkGateMutants()
	mutated := make([]string, len(mutants))
	for i, m := range mutants {
		query, err := replaceOnce(store.ActiveWorkSummaryQuery, m.old, m.replacement)
		if err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
		mutated[i] = query
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	differ := make(map[string][]string, len(mutants))
	for _, tc := range append(historyEdgeCases(), historyFixtureCases()...) {
		resetHistoryCase(ctx, t, conn)
		tc.seed(ctx, t, conn)
		for i, m := range mutants {
			if diff := diffAgainstOracle(ctx, t, conn, mutated[i], tc.asOf); !diff.equal() {
				differ[m.name] = append(differ[m.name], tc.name)
			}
		}
	}
	for _, m := range mutants {
		switch {
		case m.wantEqual && len(differ[m.name]) > 0:
			t.Errorf("%s: want equal everywhere, differs on %s", m.name, strings.Join(differ[m.name], ", "))
		case !m.wantEqual && len(differ[m.name]) == 0:
			t.Errorf("%s: matched the oracle on every case", m.name)
		default:
			t.Logf("%s: differs on [%s]", m.name, strings.Join(differ[m.name], ", "))
		}
	}
}

// TestActiveWorkSummaryGateResolvesTableByRegclass proves the gate reads the
// statistics of the fact_work_items the statement scans, not of
// current_schema(): with pg_catalog first on the search_path, the gate still
// estimates the analyzed 20%-live fixture, while the current_schema() control
// finds no statistics and estimates 0, the always-grouped vacuous gate.
func TestActiveWorkSummaryGateResolvesTableByRegclass(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the #7009 gate regclass proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the #7009 gate regclass proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	historyExec(ctx, t, conn, historyBusyWorkSQL)
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("fixture schema: %v", err)
	}
	historyExec(ctx, t, conn, "SET search_path TO pg_catalog, "+schema)
	defer historyExec(ctx, t, conn, "SET search_path TO "+schema+", public")
	estimate := func(expr string) float64 {
		var value float64
		if err := conn.QueryRowContext(ctx, "SELECT "+expr).Scan(&value); err != nil {
			t.Fatalf("gate estimate: %v", err)
		}
		return value
	}
	if got := estimate(store.ActiveWorkLiveFractionEstimate); got < 0.15 || got > 0.25 {
		t.Fatalf("regclass gate estimate = %v with pg_catalog first on the search_path, want the fixture's 0.2", got)
	}
	if got := estimate(gateRegclassControl(t)); got != 0 {
		t.Fatalf("current_schema() control estimate = %v, want 0 (no statistics in pg_catalog)", got)
	}
}

// TestSupersededProjectorDeadLettersExcludedWhileActiveTriggersDegradedLive is
// the #13681 regression proof: superseded-generation stage='projector'
// dead_letter work items (both older-than-active and retired NULL-active
// superseded generations) are excluded from active work summary counts and do
// not degrade status health in either the grouped or detail branch, while an
// active-generation stage='projector' dead_letter work item stays visible and
// degrades status health.
func TestSupersededProjectorDeadLettersExcludedWhileActiveTriggersDegradedLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13681 superseded projector dead-letter proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	resetHistoryCase(ctx, t, conn)

	historyScopes(ctx, t, conn,
		[2]string{"s-sup", "g-sup-new"},
		[2]string{"s-ret", ""},
	)
	historyGenerations(ctx, t, conn,
		[4]string{"g-sup-old", "s-sup", "2026-10-04 00:00:00+00", "superseded"},
		[4]string{"g-sup-new", "s-sup", "2026-10-05 00:00:00+00", "active"},
		[4]string{"g-ret-old", "s-ret", "2026-10-04 00:00:00+00", "superseded"},
	)
	historyWorkRows(ctx, t, conn,
		historyWork{
			id: "w-proj-sup-dead", scope: "s-sup", gen: "g-sup-old",
			stage: "projector", domain: "source_local", status: "dead_letter",
			failureClass: "projector_error", created: historyCreated, updated: historyUpdated,
		},
		historyWork{
			id: "w-proj-ret-dead", scope: "s-ret", gen: "g-ret-old",
			stage: "projector", domain: "source_local", status: "dead_letter",
			failureClass: "projector_error", created: historyCreated, updated: historyUpdated,
		},
	)
	historyExec(ctx, t, conn, "ANALYZE")

	runForcedSummary := func(threshold string) store.ActiveWorkSummary {
		t.Helper()
		q, err := activeWorkSummaryForcedGate(store.ActiveWorkSummaryQuery, threshold)
		if err != nil {
			t.Fatalf("force gate %s: %v", threshold, err)
		}
		rows, err := conn.QueryContext(ctx, q, historyEdgeAsOf)
		if err != nil {
			t.Fatalf("query forced %s: %v", threshold, err)
		}
		defer func() { _ = rows.Close() }()
		out := store.ActiveWorkSummary{
			StageCounts:    []statuspkg.StageStatusCount{},
			DomainBacklogs: []statuspkg.DomainBacklog{},
			Blockages:      []queue.Blockage{},
		}
		for rows.Next() {
			var section, raw string
			var ordinal int64
			if err := rows.Scan(&section, &ordinal, &raw); err != nil {
				t.Fatalf("scan forced %s: %v", threshold, err)
			}
			if err := out.Add(section, raw); err != nil {
				t.Fatalf("decode forced %s: %v", threshold, err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows forced %s: %v", threshold, err)
		}
		return out
	}

	// Only superseded projector dead letters exist: both grouped and detail
	// branches must report 0 dead letters and healthy status.
	for name, threshold := range map[string]string{"grouped": activeWorkForceGrouped, "detail": activeWorkForceDetail} {
		sum := runForcedSummary(threshold)
		if sum.Queue.DeadLetter != 0 {
			t.Fatalf("%s: superseded projector dead letters leaked into Queue.DeadLetter = %d, want 0", name, sum.Queue.DeadLetter)
		}
		if len(sum.DomainBacklogs) != 0 {
			t.Fatalf("%s: superseded projector dead letters leaked into DomainBacklogs = %+v, want empty", name, sum.DomainBacklogs)
		}
		if sum.LatestFailure != nil {
			t.Fatalf("%s: superseded projector dead letter leaked into LatestFailure = %+v, want nil", name, sum.LatestFailure)
		}
		report := statuspkg.BuildReport(statuspkg.RawSnapshot{
			AsOf:           historyEdgeAsOf,
			StageCounts:    sum.StageCounts,
			DomainBacklogs: sum.DomainBacklogs,
			Queue:          sum.Queue,
		}, statuspkg.DefaultOptions())
		if report.Health.State != "healthy" {
			t.Fatalf("%s: Health.State = %q (reasons=%v), want healthy", name, report.Health.State, report.Health.Reasons)
		}
	}

	// Parity between materialized and per-row CTEs.
	selectIDs := func(cte string) []string {
		return statusSemanticsRows(ctx, t, conn,
			"WITH "+cte+" SELECT work_item_id FROM active_fact_work_items ORDER BY work_item_id")
	}
	if got := selectIDs(pgshared.ActiveFactWorkItemsCTE); len(got) != 0 {
		t.Fatalf("ActiveFactWorkItemsCTE visible rows = %v, want empty", got)
	}
	if got := selectIDs(pgshared.ActiveFactWorkItemsPerRowCTE); len(got) != 0 {
		t.Fatalf("ActiveFactWorkItemsPerRowCTE visible rows = %v, want empty", got)
	}

	// Positive control: an active-generation projector dead letter MUST remain
	// visible and trigger degraded health in both branches.
	historyWorkRows(ctx, t, conn,
		historyWork{
			id: "w-proj-active-dead", scope: "s-sup", gen: "g-sup-new",
			stage: "projector", domain: "source_local", status: "dead_letter",
			failureClass: "projector_active_error", created: historyCreated, updated: historyUpdated,
		},
	)
	historyExec(ctx, t, conn, "ANALYZE")

	for name, threshold := range map[string]string{"grouped": activeWorkForceGrouped, "detail": activeWorkForceDetail} {
		sum := runForcedSummary(threshold)
		if sum.Queue.DeadLetter != 1 {
			t.Fatalf("%s: active projector dead letter Queue.DeadLetter = %d, want 1", name, sum.Queue.DeadLetter)
		}
		if len(sum.DomainBacklogs) != 1 || sum.DomainBacklogs[0].Domain != "source_local" || sum.DomainBacklogs[0].DeadLetter != 1 {
			t.Fatalf("%s: active projector dead letter DomainBacklogs = %+v, want source_local dead_letter=1", name, sum.DomainBacklogs)
		}
		if sum.LatestFailure == nil || sum.LatestFailure.WorkItemID != "w-proj-active-dead" {
			t.Fatalf("%s: active projector dead letter LatestFailure = %+v, want w-proj-active-dead", name, sum.LatestFailure)
		}
		report := statuspkg.BuildReport(statuspkg.RawSnapshot{
			AsOf:           historyEdgeAsOf,
			StageCounts:    sum.StageCounts,
			DomainBacklogs: sum.DomainBacklogs,
			Queue:          sum.Queue,
		}, statuspkg.DefaultOptions())
		if report.Health.State != "degraded" {
			t.Fatalf("%s: Health.State = %q (reasons=%v), want degraded", name, report.Health.State, report.Health.Reasons)
		}
	}
}

// TestWorkflowPendingExcludesDeactivatedAndAbandonedWhileActiveReportsLive is
// the #13681 regression proof for workflow coordinator status and backpressure:
// pending workflow_work_items belonging to disabled, non-claiming, or
// deactivated collector_instances are excluded at any age and orphaned rows
// absent from collector_instances are excluded once older than 7 days, while
// pending rows on live enabled, claims-enabled instances remain counted at any
// age (including >7 days) and trigger stalled health past StallAfter.
func TestWorkflowPendingExcludesDeactivatedAndAbandonedWhileActiveReportsLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13681 workflow stale pending proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	asOf := time.Date(2026, time.December, 31, 4, 0, 0, 0, time.UTC)

	historyExec(ctx, t, conn, `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, bootstrap, claims_enabled,
  display_name, configuration, last_observed_at, deactivated_at, created_at, updated_at)
VALUES
  ('inst-deact', 'sbom_attestation', 'continuous', false, false, false, 'Deactivated', '{}'::jsonb, $1, $2, $3, $2),
  ('inst-noclaim', 'git', 'continuous', true, false, false, 'NonClaiming', '{}'::jsonb, $1, NULL, $3, $1),
  ('inst-active', 'git', 'continuous', true, false, true, 'Active', '{}'::jsonb, $1, NULL, $3, $1)`,
		asOf.Add(-5*time.Minute), asOf.Add(-5*24*time.Hour), asOf.Add(-60*24*time.Hour))

	historyExec(ctx, t, conn, `
INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-1', 'schedule', 'completed', $1, $1)`, asOf.Add(-60*24*time.Hour))

	historyExec(ctx, t, conn, `
INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, source_system,
  scope_id, acceptance_unit_id, source_run_id, generation_id, status, visible_at, last_failure_class, created_at, updated_at)
VALUES
  ('wi-deact-old', 'run-1', 'sbom_attestation', 'inst-deact', 'sbom', 's-1', 'au-1', 'sr-1', 'g-1', 'pending', NULL, '', $1, $1),
  ('wi-deact-fresh', 'run-1', 'sbom_attestation', 'inst-deact', 'sbom', 's-2', 'au-2', 'sr-2', 'g-2', 'pending', NULL, '', $2, $2),
  ('wi-deact-backoff', 'run-1', 'sbom_attestation', 'inst-deact', 'sbom', 's-2b', 'au-2b', 'sr-2b', 'g-2b', 'pending', $5, 'rate_limited', $2, $2),
  ('wi-noclaim', 'run-1', 'git', 'inst-noclaim', 'git', 's-3', 'au-3', 'sr-3', 'g-3', 'pending', NULL, '', $3, $3),
  ('wi-orphan-abandoned', 'run-1', 'sbom_attestation', 'inst-orphan-gone', 'sbom', 's-4', 'au-4', 'sr-4', 'g-4', 'pending', NULL, '', $4, $4)`,
		asOf.Add(-52*24*time.Hour),
		asOf.Add(-2*time.Minute),
		asOf.Add(-1*time.Hour),
		asOf.Add(-17*24*time.Hour),
		asOf.Add(5*time.Minute))

	queryer := sqlConnQueryer{conn: conn}
	coord, err := store.ReadCoordinatorSnapshot(ctx, queryer, asOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("ReadCoordinatorSnapshot() error = %v", err)
	}
	if coord == nil {
		t.Fatal("ReadCoordinatorSnapshot() = nil, want non-nil")
	}
	if coord.OldestPendingAge != 0 {
		t.Fatalf("OldestPendingAge = %v, want 0 when only deactivated/non-claiming/abandoned pending rows exist", coord.OldestPendingAge)
	}
	for _, c := range coord.WorkItemStatusCounts {
		if c.Name == "pending" && c.Count != 0 {
			t.Fatalf("WorkItemStatusCounts[pending] = %d, want 0", c.Count)
		}
	}
	if len(coord.CollectorBackpressure) != 0 {
		t.Fatalf("CollectorBackpressure = %+v, want empty when only excluded pending rows exist", coord.CollectorBackpressure)
	}
	// Directly verify WorkflowCollectorBackpressureFailureClassQuery excludes
	// deactivated pending backoff rows (wi-deact-backoff / rate_limited) so
	// the NOT EXISTS guard is proven independent of byKey filtering.
	var deactFailureClassRows int
	if err := conn.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM (`+store.WorkflowCollectorBackpressureFailureClassQuery+`) AS fc`,
		asOf.UTC(),
	).Scan(&deactFailureClassRows); err != nil {
		t.Fatalf("count WorkflowCollectorBackpressureFailureClassQuery (deactivated only): %v", err)
	}
	if deactFailureClassRows != 0 {
		t.Fatalf("WorkflowCollectorBackpressureFailureClassQuery returned %d rows for deactivated pending backoff, want 0", deactFailureClassRows)
	}
	report := statuspkg.BuildReport(statuspkg.RawSnapshot{
		AsOf:        asOf,
		Coordinator: coord,
	}, statuspkg.DefaultOptions())
	if report.Health.State != "healthy" {
		t.Fatalf("Health.State = %q (reasons=%v), want healthy", report.Health.State, report.Health.Reasons)
	}

	// Positive control: a >7-day pending item and a future-backoff pending item
	// for an active claiming instance MUST be reported accurately (including
	// FailureClassCounts) and trigger stalled health so a genuine >7d backlog on
	// a live instance never disappears.
	historyExec(ctx, t, conn, `
INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, source_system,
  scope_id, acceptance_unit_id, source_run_id, generation_id, status, visible_at, last_failure_class, created_at, updated_at)
VALUES
  ('wi-active-stalled', 'run-1', 'git', 'inst-active', 'git', 's-5', 'au-5', 'sr-5', 'g-5', 'pending', NULL, '', $1, $1),
  ('wi-active-backoff', 'run-1', 'git', 'inst-active', 'git', 's-6', 'au-6', 'sr-6', 'g-6', 'pending', $2, 'upstream_timeout', $3, $3)`,
		asOf.Add(-10*24*time.Hour), asOf.Add(5*time.Minute), asOf.Add(-30*time.Minute))

	coord, err = store.ReadCoordinatorSnapshot(ctx, queryer, asOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		t.Fatalf("ReadCoordinatorSnapshot() with active pending error = %v", err)
	}
	if coord.OldestPendingAge != 10*24*time.Hour {
		t.Fatalf("OldestPendingAge = %v, want 240h", coord.OldestPendingAge)
	}
	pendingCount := 0
	for _, c := range coord.WorkItemStatusCounts {
		if c.Name == "pending" {
			pendingCount = c.Count
		}
	}
	if pendingCount != 2 {
		t.Fatalf("WorkItemStatusCounts[pending] = %d, want 2", pendingCount)
	}
	if len(coord.CollectorBackpressure) != 1 ||
		coord.CollectorBackpressure[0].CollectorInstanceID != "inst-active" ||
		coord.CollectorBackpressure[0].Pending != 2 ||
		coord.CollectorBackpressure[0].Retrying != 1 ||
		coord.CollectorBackpressure[0].OldestPendingAge != 10*24*time.Hour {
		t.Fatalf("CollectorBackpressure = %+v, want single inst-active row pending=2 retrying=1 age=240h", coord.CollectorBackpressure)
	}
	fcByName := map[string]int{}
	for _, fc := range coord.CollectorBackpressure[0].FailureClassCounts {
		fcByName[fc.Name] = fc.Count
	}
	if fcByName["upstream_timeout"] != 1 || fcByName["rate_limited"] != 0 {
		t.Fatalf("FailureClassCounts = %+v, want upstream_timeout=1 rate_limited=0", coord.CollectorBackpressure[0].FailureClassCounts)
	}
	report = statuspkg.BuildReport(statuspkg.RawSnapshot{
		AsOf:        asOf,
		Coordinator: coord,
	}, statuspkg.DefaultOptions())
	if report.Health.State != "stalled" {
		t.Fatalf("Health.State = %q (reasons=%v), want stalled", report.Health.State, report.Health.Reasons)
	}
}

// TestGenerationAndWorkItemStatusExcludeSupersededAndAbandonedFailedGenerations13681
// proves the #13681 live PostgreSQL semantics for generationCountsQuery and
// ActiveWorkSummaryQuery together:
//   - Superseded failed generations (scope has a newer active_generation_id)
//     are excluded from both generation_counts["failed"] and queue.dead_letter.
//   - Never-activated failed generations older than 7 days with no live work
//     are excluded for one-shot vulnerability_intelligence scopes and for
//     repository scopes whose latest selection observations are non-selected.
//   - Recent (<=7d) failures, >7d failures that still have live work, and >7d
//     failures on selected (or unobserved) repositories remain counted in both
//     generation_counts["failed"] and queue.dead_letter so live operator
//     degradation is never hidden.
func TestGenerationAndWorkItemStatusExcludeSupersededAndAbandonedFailedGenerations13681(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13681 failed generation live proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	asOf := time.Date(2026, time.December, 31, 14, 0, 0, 0, time.UTC)

	// 1. Superseded failed generation (newer active generation exists) -> EXCLUDED.
	historyExec(ctx, t, conn, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES
  ('pkg-superseded', 'package_registry', 'jfrog', 'pkg-superseded', 'package_registry', 'pkg-superseded', $1, $1, 'active', NULL, '{}'::jsonb),
  ('vi-old-abandoned', 'vulnerability_intelligence', 'vuln-intel', 'vi-old-abandoned', 'vulnerability_intelligence', 'vi-old-abandoned', $1, $1, 'failed', NULL, '{}'::jsonb),
  ('repo-unlisted-old', 'repository', 'git', 'repo-unlisted-old', 'git', 'repo-unlisted-old', $1, $1, 'failed', NULL, '{}'::jsonb)`,
		asOf.Add(-40*24*time.Hour))
	historyExec(ctx, t, conn, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at, projection_write_started_at, payload)
VALUES
  ('gen-pkg-old-failed', 'pkg-superseded', 'snapshot', 'failed', $1, $1, $1, $1, '{}'::jsonb),
  ('gen-pkg-active', 'pkg-superseded', 'snapshot', 'active', $2, $2, $2, $2, '{}'::jsonb),
  ('gen-vi-old', 'vi-old-abandoned', 'snapshot', 'failed', $1, $1, NULL, $1, '{}'::jsonb),
  ('gen-repo-unlisted', 'repo-unlisted-old', 'snapshot', 'failed', $1, $1, NULL, $1, '{}'::jsonb)`,
		asOf.Add(-40*24*time.Hour), asOf.Add(-2*24*time.Hour))
	historyExec(ctx, t, conn, `
UPDATE ingestion_scopes SET active_generation_id = 'gen-pkg-active' WHERE scope_id = 'pkg-superseded'`)
	historyExec(ctx, t, conn, `
INSERT INTO repository_selection_observations (scope_id, selector_id, selector_kind, selector_owner, state, upstream_classification, state_since, state_cycle_count, evaluated_at, liveness_window_seconds)
VALUES ('repo-unlisted-old', 'sel-1', 'explicit', 'owner', 'not_listed', 'renamed', $1, 1, $1, 86400)`, asOf.Add(-5*time.Minute))
	historyExec(ctx, t, conn, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at, failure_class)
VALUES
  ('wi-pkg-old', 'pkg-superseded', 'gen-pkg-old-failed', 'projector', 'source_local', 'dead_letter', 3, $1, $1, 'admission_timeout'),
  ('wi-vi-old', 'vi-old-abandoned', 'gen-vi-old', 'projector', 'source_local', 'dead_letter', 3, $1, $1, 'admission_timeout'),
  ('wi-repo-unlisted', 'repo-unlisted-old', 'gen-repo-unlisted', 'projector', 'source_local', 'dead_letter', 3, $1, $1, 'admission_timeout')`,
		asOf.Add(-40*24*time.Hour))

	queryer := sqlConnQueryer{conn: conn}
	statusStore := store.NewStatusStore(queryer)
	snap, err := statusStore.ReadRawSnapshot(ctx, asOf)
	if err != nil {
		t.Fatalf("ReadRawSnapshot() historical-only error = %v", err)
	}
	if snap.GenerationHistory.Failed != 0 {
		t.Fatalf("GenerationHistory.Failed = %d, want 0 for superseded + abandoned historical failures", snap.GenerationHistory.Failed)
	}
	if snap.Queue.DeadLetter != 0 {
		t.Fatalf("Queue.DeadLetter = %d, want 0 for superseded + abandoned historical dead letters", snap.Queue.DeadLetter)
	}
	report := statuspkg.BuildReport(snap, statuspkg.DefaultOptions())
	if report.Health.State != "healthy" {
		t.Fatalf("Health.State = %q (reasons=%v), want healthy", report.Health.State, report.Health.Reasons)
	}

	// Positive controls: MUST STAY VISIBLE and trigger degraded:
	//  - vi-recent (<=7d failed)
	//  - vi-old-with-live-work (>7d failed but has retrying work)
	//  - repo-selected-old (>7d failed on selected repo)
	//  - repo-unobserved-old (>7d failed on repo with no selection observation)
	historyExec(ctx, t, conn, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES
  ('vi-recent', 'vulnerability_intelligence', 'vuln-intel', 'vi-recent', 'vulnerability_intelligence', 'vi-recent', $1, $1, 'failed', NULL, '{}'::jsonb),
  ('vi-old-live', 'vulnerability_intelligence', 'vuln-intel', 'vi-old-live', 'vulnerability_intelligence', 'vi-old-live', $2, $2, 'failed', NULL, '{}'::jsonb),
  ('repo-selected-old', 'repository', 'git', 'repo-selected-old', 'git', 'repo-selected-old', $2, $2, 'failed', NULL, '{}'::jsonb),
  ('repo-unobserved-old', 'repository', 'git', 'repo-unobserved-old', 'git', 'repo-unobserved-old', $2, $2, 'failed', NULL, '{}'::jsonb)`,
		asOf.Add(-2*24*time.Hour), asOf.Add(-40*24*time.Hour))
	historyExec(ctx, t, conn, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, status, observed_at, ingested_at, activated_at, projection_write_started_at, payload)
VALUES
  ('gen-vi-recent', 'vi-recent', 'snapshot', 'failed', $1, $1, NULL, $1, '{}'::jsonb),
  ('gen-vi-old-live', 'vi-old-live', 'snapshot', 'failed', $2, $2, NULL, $2, '{}'::jsonb),
  ('gen-repo-selected', 'repo-selected-old', 'snapshot', 'failed', $2, $2, NULL, $2, '{}'::jsonb),
  ('gen-repo-unobserved', 'repo-unobserved-old', 'snapshot', 'failed', $2, $2, NULL, $2, '{}'::jsonb)`,
		asOf.Add(-2*24*time.Hour), asOf.Add(-40*24*time.Hour))
	historyExec(ctx, t, conn, `
INSERT INTO repository_selection_observations (scope_id, selector_id, selector_kind, selector_owner, state, upstream_classification, state_since, state_cycle_count, evaluated_at, liveness_window_seconds)
VALUES ('repo-selected-old', 'sel-1', 'explicit', 'owner', 'selected', NULL, $1, 1, $1, 86400)`, asOf.Add(-5*time.Minute))
	historyExec(ctx, t, conn, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, attempt_count, created_at, updated_at, failure_class)
VALUES
  ('wi-vi-recent', 'vi-recent', 'gen-vi-recent', 'projector', 'source_local', 'dead_letter', 3, $1, $1, 'admission_timeout'),
  ('wi-vi-old-live-dl', 'vi-old-live', 'gen-vi-old-live', 'projector', 'source_local', 'dead_letter', 3, $2, $2, 'admission_timeout'),
  ('wi-vi-old-live-retry', 'vi-old-live', 'gen-vi-old-live', 'reducer', 'source_local', 'retrying', 1, $3, $3, 'transient'),
  ('wi-repo-selected', 'repo-selected-old', 'gen-repo-selected', 'projector', 'source_local', 'dead_letter', 3, $2, $2, 'admission_timeout'),
  ('wi-repo-unobserved', 'repo-unobserved-old', 'gen-repo-unobserved', 'projector', 'source_local', 'dead_letter', 3, $2, $2, 'admission_timeout')`,
		asOf.Add(-2*24*time.Hour), asOf.Add(-40*24*time.Hour), asOf.Add(-1*time.Minute))

	snap, err = statusStore.ReadRawSnapshot(ctx, asOf)
	if err != nil {
		t.Fatalf("ReadRawSnapshot() with live failures error = %v", err)
	}
	if snap.GenerationHistory.Failed != 4 {
		t.Fatalf("GenerationHistory.Failed = %d, want 4", snap.GenerationHistory.Failed)
	}
	if snap.Queue.DeadLetter != 4 {
		t.Fatalf("Queue.DeadLetter = %d, want 4", snap.Queue.DeadLetter)
	}
	report = statuspkg.BuildReport(snap, statuspkg.DefaultOptions())
	if report.Health.State != "degraded" {
		t.Fatalf("Health.State = %q (reasons=%v), want degraded", report.Health.State, report.Health.Reasons)
	}
}
