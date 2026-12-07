// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

type winnersExplainJSON struct {
	PlanningTime  float64 `json:"Planning Time"`
	ExecutionTime float64 `json:"Execution Time"`
	Plan          struct {
		NodeType         string `json:"Node Type"`
		SharedHitBlocks  int64  `json:"Shared Hit Blocks"`
		SharedReadBlocks int64  `json:"Shared Read Blocks"`
	} `json:"Plan"`
	JIT *struct {
		Functions int `json:"Functions"`
	} `json:"JIT"`
}

type winnersBenchmarkStats struct {
	medianPlanMS  float64
	medianExecMS  float64
	sharedHit     int64
	sharedRead    int64
	hasJIT        bool
	samplePlanTxt string
}

func collectLiveExplainPlan(t *testing.T, ctx context.Context, conn *sql.Conn, explainSQL string, args ...any) string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, explainSQL, args...)
	if err != nil {
		t.Fatalf("run EXPLAIN: %v\nSQL:\n%s", err, explainSQL)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		lines = append(lines, fmt.Sprintf("  %s", line))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func collectTxExplainPlan(t *testing.T, ctx context.Context, tx *sql.Tx, explainSQL string, args ...any) string {
	t.Helper()
	rows, err := tx.QueryContext(ctx, explainSQL, args...)
	if err != nil {
		t.Fatalf("run tx EXPLAIN: %v\nSQL:\n%s", err, explainSQL)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan tx EXPLAIN line: %v", err)
		}
		lines = append(lines, fmt.Sprintf("  %s", line))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tx EXPLAIN lines: %v", err)
	}
	return strings.Join(lines, "\n")
}

func legacyWinnersExecuteSQL(stmtName string, filter FindingFilter, readAt time.Time) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return fmt.Sprintf(
		"EXECUTE %s(%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %d, %s, %s, %s, %d, %s, %t, '{}'::text[], '{}'::text[], %s::timestamptz, false, '', '', '', '', '{}'::text[], '', '')",
		stmtName,
		quote(FindingFactKind), quote(filter.CVEID), quote(filter.PackageID), quote(filter.RepositoryID),
		quote(filter.SubjectDigest), quote(filter.Status), quote(filter.AdvisoryID), quote(filter.Ecosystem),
		quote(filter.ServiceID), quote(filter.WorkloadID), quote(filter.Environment), quote(filter.Severity),
		quote(filter.DetectionProfile), quote(filter.PriorityBucket), filter.MinPriorityScore,
		quote(filter.ImageRef), quote(filter.AfterFindingID), quote(NormalizeSort(filter.Sort)), filter.Limit,
		quote(filter.SuppressionState), filter.IncludeSuppressed, quote(readAt.UTC().Format(time.RFC3339Nano)),
	)
}

// legacyWinnersPrepareTypes types the 32 PREPARE parameters of
// ListFindingsFromWinnersQuery: the 30 historical binds plus KEV ($31) and
// reachability ($32), both text (#12259).
const legacyWinnersPrepareTypes = "(text, text, text, text, text, text, text, text, text, text, text, text, text, text, integer, text, text, text, integer, text, boolean, text[], text[], timestamptz, boolean, text, text, text, text, text[], text, text)"

func newWinnersExecuteSQL(stmtName string, filter FindingFilter, readAt time.Time) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	if filter.AfterFindingID != "" {
		return fmt.Sprintf("EXECUTE %s(%s::timestamptz, %s, %s, %s, %d)",
			stmtName, quote(readAt.UTC().Format(time.RFC3339Nano)),
			quote(filter.RepositoryID), quote(filter.Severity), quote(filter.AfterFindingID), filter.Limit)
	}
	return fmt.Sprintf("EXECUTE %s(%s::timestamptz, %s, %s, %d)",
		stmtName, quote(readAt.UTC().Format(time.RFC3339Nano)),
		quote(filter.RepositoryID), quote(filter.Severity), filter.Limit)
}

func measurePreparedPlanInTx(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	dropCompositeIndex bool,
	planCacheMode string,
	stmtName string,
	prepareSQL string,
	executeSQL string,
) winnersBenchmarkStats {
	t.Helper()
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin benchmark tx (%s): %v", stmtName, err)
	}
	defer func() {
		_, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName)
		_ = tx.Rollback()
	}()
	if dropCompositeIndex {
		if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS supply_chain_impact_winners_repo_severity_priority_idx"); err != nil {
			t.Fatalf("drop composite index in rolled-back tx: %v", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planCacheMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", planCacheMode, err)
	}
	if _, err := tx.ExecContext(ctx, prepareSQL); err != nil {
		t.Fatalf("prepare %s: %v", stmtName, err)
	}

	const warmups = 1
	const samples = 9
	planTimes := make([]float64, 0, samples)
	execTimes := make([]float64, 0, samples)
	var last winnersExplainJSON
	for i := range warmups + samples {
		var raw []byte
		if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+executeSQL).Scan(&raw); err != nil {
			t.Fatalf("explain json %s iter %d: %v", stmtName, i, err)
		}
		var docs []winnersExplainJSON
		if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
			t.Fatalf("decode explain json %s: err=%v len=%d", stmtName, err, len(docs))
		}
		if i >= warmups {
			planTimes = append(planTimes, docs[0].PlanningTime)
			execTimes = append(execTimes, docs[0].ExecutionTime)
			last = docs[0]
		}
	}
	sampleTxt := collectTxExplainPlan(t, ctx, tx, "EXPLAIN (ANALYZE, BUFFERS) "+executeSQL)
	sort.Float64s(planTimes)
	sort.Float64s(execTimes)
	return winnersBenchmarkStats{
		medianPlanMS:  planTimes[len(planTimes)/2],
		medianExecMS:  execTimes[len(execTimes)/2],
		sharedHit:     last.Plan.SharedHitBlocks,
		sharedRead:    last.Plan.SharedReadBlocks,
		hasJIT:        last.JIT != nil && last.JIT.Functions > 0,
		samplePlanTxt: sampleTxt,
	}
}

func runRouteWinnersBeforeAfterComparison(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	readAt time.Time,
	cases []struct {
		name   string
		filter FindingFilter
	},
) {
	t.Helper()
	for _, tc := range cases {
		newSQL, newArgs := BuildListFindingsFromWinnersQuery(tc.filter, readAt)
		legacyArgs := append([]any{
			FindingFactKind,
			tc.filter.CVEID, tc.filter.PackageID, tc.filter.RepositoryID, tc.filter.SubjectDigest,
			tc.filter.Status, tc.filter.AdvisoryID, tc.filter.Ecosystem,
			tc.filter.ServiceID, tc.filter.WorkloadID, tc.filter.Environment,
			tc.filter.Severity, tc.filter.DetectionProfile, tc.filter.PriorityBucket,
			tc.filter.MinPriorityScore, tc.filter.ImageRef, tc.filter.AfterFindingID,
			NormalizeSort(tc.filter.Sort), tc.filter.Limit,
			tc.filter.SuppressionState, tc.filter.IncludeSuppressed,
			"{}", "{}", readAt,
		}, supplyChainImpactCallerAuthorizationArgs(ctx)...)
		// KEV ($31) and reachability ($32) ride after the
		// caller-authorization binds, mirroring PostgresFindingStore (#12259).
		legacyArgs = append(legacyArgs, tc.filter.KEV, tc.filter.Reachability)

		wantRows, err := database.QueryContext(ctx, ListFindingsFromWinnersQuery, legacyArgs...)
		if err != nil {
			t.Fatalf("%s legacy query: %v", tc.name, err)
		}
		want, err := scanSupplyChainImpactFindingRows(wantRows, tc.filter.Limit)
		if err != nil {
			t.Fatalf("%s scan legacy: %v", tc.name, err)
		}
		gotRows, err := database.QueryContext(ctx, newSQL, newArgs...)
		if err != nil {
			t.Fatalf("%s new query: %v", tc.name, err)
		}
		got, err := scanSupplyChainImpactFindingRows(gotRows, tc.filter.Limit)
		if err != nil {
			t.Fatalf("%s scan new: %v", tc.name, err)
		}
		wantJSON, _ := json.Marshal(want)
		gotJSON, _ := json.Marshal(got)
		if string(wantJSON) != string(gotJSON) {
			t.Fatalf("%s legacy vs BuildListFindingsFromWinnersQuery parity mismatch:\nlegacy: %s\nnew:    %s", tc.name, wantJSON, gotJSON)
		}

		afterStats := measurePreparedPlanInTx(
			t, ctx, database, false, "force_generic_plan",
			"after_"+tc.name,
			"PREPARE after_"+tc.name+" AS "+newSQL,
			newWinnersExecuteSQL("after_"+tc.name, tc.filter, readAt),
		)
		beforeStats := measurePreparedPlanInTx(
			t, ctx, database, true, "force_generic_plan",
			"before_"+tc.name,
			"PREPARE before_"+tc.name+legacyWinnersPrepareTypes+" AS "+ListFindingsFromWinnersQuery,
			legacyWinnersExecuteSQL("before_"+tc.name, tc.filter, readAt),
		)
		t.Logf(
			"BEFORE/AFTER %s [25k rows, plan_cache_mode=force_generic_plan]:\n"+
				"  BEFORE (ListFindingsFromWinnersQuery without composite idx): median_plan=%.3fms median_exec=%.3fms shared_hit=%d shared_read=%d jit=%t\n%s\n"+
				"  AFTER  (BuildListFindingsFromWinnersQuery with composite idx): median_plan=%.3fms median_exec=%.3fms shared_hit=%d shared_read=%d jit=%t\n%s",
			tc.name,
			beforeStats.medianPlanMS, beforeStats.medianExecMS, beforeStats.sharedHit, beforeStats.sharedRead, beforeStats.hasJIT, beforeStats.samplePlanTxt,
			afterStats.medianPlanMS, afterStats.medianExecMS, afterStats.sharedHit, afterStats.sharedRead, afterStats.hasJIT, afterStats.samplePlanTxt,
		)
	}
}
