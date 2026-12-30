// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// replayBaselineCountingError is a counting retryable reducer failure: it
// spends the retry budget, unlike the non-counting readiness classes.
type replayBaselineCountingError struct{}

func (replayBaselineCountingError) Error() string   { return "transient reducer failure" }
func (replayBaselineCountingError) Retryable() bool { return true }

// replayBaselineIntent builds the intent a replayed reducer dead letter
// claims with: the claim fence keeps counting (attempt 4) while the baseline
// records the attempt the replay saw (3).
func replayBaselineIntent() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:              "replayed-reducer-1",
		AttemptCount:          4,
		ReplayAttemptBaseline: 3,
	}
}

// TestReducerQueueFailRetriesFirstCountingFailureAfterReplay is the #11184
// regression: a reducer row dead-lettered at attempt 3 and replayed keeps
// attempt_count 3 with replay_attempt_baseline 3; its first claim counts 4.
// That first counting failure must retry as a new row's does. Before the fix
// 4 < 3 was false and the row dead-lettered at once.
func TestReducerQueueFailRetriesFirstCountingFailureAfterReplay(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	db := &fakeExecQueryer{}
	queue := reducerqueue.NewReducerQueue(db, "reducer-1", time.Minute)
	queue.RetryDelay = 2 * time.Minute
	queue.MaxAttempts = 3
	queue.Now = func() time.Time { return now }

	if err := queue.Fail(context.Background(), replayBaselineIntent(), replayBaselineCountingError{}); err != nil {
		t.Fatalf("Fail() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
		t.Fatalf("first counting failure after replay should retry, query:\n%s", db.queries[0].query)
	}
}

// TestReducerQueueFailReplayBackoffMatchesNewRow proves the first counting
// failure after a replay backs off as a new row's first failure does (attempt
// input 1), not as the claim fence's attempt 4 would.
func TestReducerQueueFailReplayBackoffMatchesNewRow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	nextAttempt := func(intent reducercontract.Intent) time.Time {
		t.Helper()
		db := &fakeExecQueryer{}
		queue := reducerqueue.NewReducerQueue(db, "reducer-1", time.Minute)
		queue.RetryDelay = 2 * time.Minute
		queue.MaxAttempts = 10
		queue.Now = func() time.Time { return now }
		if err := queue.Fail(context.Background(), intent, replayBaselineCountingError{}); err != nil {
			t.Fatalf("Fail() error = %v, want nil", err)
		}
		if got, want := len(db.queries), 1; got != want {
			t.Fatalf("query count = %d, want %d", got, want)
		}
		if query := db.queries[0].query; !strings.Contains(query, "status = 'retrying'") {
			t.Fatalf("Fail() should retry, query:\n%s", db.queries[0].query)
		}
		at, ok := db.queries[0].args[4].(time.Time)
		if !ok {
			t.Fatalf("retry arg $5 = %T, want next_attempt_at time", db.queries[0].args[4])
		}
		return at
	}
	fresh := nextAttempt(reducercontract.Intent{IntentID: "fresh", AttemptCount: 1})
	replayed := nextAttempt(replayBaselineIntent())
	unreplayed := nextAttempt(reducercontract.Intent{IntentID: "unreplayed", AttemptCount: 4})
	if !replayed.Equal(fresh) {
		t.Fatalf("replayed first failure retries at %v, want the new-row delay %v", replayed.Sub(now), fresh.Sub(now))
	}
	if !unreplayed.After(fresh) {
		t.Fatalf("attempt 4 without a baseline retries at %v, want a longer delay than %v", unreplayed.Sub(now), fresh.Sub(now))
	}
}

// TestReducerQueueRetryBaselineDifferential pins the #11184 retry budget
// against the rule it extends: with baseline 0 every attempt decides exactly
// as before (attempt < MaxAttempts), and with baseline b a cell decides as
// the baseline-0 cell b attempts earlier, because the claims before the
// replay no longer count. The non-counting readiness branch never reads the
// baseline.
func TestReducerQueueRetryBaselineDifferential(t *testing.T) {
	t.Parallel()

	queue := reducerqueue.ReducerQueue{MaxAttempts: 3}
	decide := func(attempts, baseline int) bool {
		return queue.Retryable(replayBaselineCountingError{}, "", reducercontract.Intent{
			AttemptCount:          attempts,
			ReplayAttemptBaseline: baseline,
		})
	}
	cells := 0
	for attempts := 1; attempts <= 10; attempts++ {
		if got := decide(attempts, 0); got != (attempts < 3) {
			t.Fatalf("baseline 0, attempt %d: retryable = %v, want %v as before the fix",
				attempts, got, attempts < 3)
		}
		for baseline := 1; baseline <= attempts; baseline++ {
			if got, want := decide(attempts, baseline), decide(attempts-baseline, 0); got != want {
				t.Fatalf("baseline %d, attempt %d: retryable = %v, want %v (the baseline-0 cell at attempt %d)",
					baseline, attempts, got, want, attempts-baseline)
			}
			cells++
		}
	}
	if cells == 0 {
		t.Fatal("differential covered no baseline cells")
	}
}

// TestScanReducerIntentReadsReplayBaseline pins the claim scan: the replay
// baseline the claim query selects rides the intent so Fail can subtract it.
func TestScanReducerIntentReadsReplayBaseline(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	rawPayload := []byte(`{"entity_key":"repo-1","reason":"replay proof","fact_id":"fact-1","source_system":"git"}`)
	rows := &fake.Rows{Data: [][]any{{
		"intent-baseline",
		"scope-1",
		"gen-1",
		"code_call_materialization",
		4,
		// #11184: the baseline rides between the attempt count and the
		// claim epoch.
		int64(3),
		int64(0),
		now,
		now,
		now,
		now,
		"",
		"",
		"",
		sql.NullString{},
		rawPayload,
	}}}
	if !rows.Next() {
		t.Fatal("staged row: want Next true")
	}
	intent, err := reducerqueue.ScanReducerIntent(rows)
	if err != nil {
		t.Fatalf("reducerqueue.ScanReducerIntent: %v", err)
	}
	if intent.AttemptCount != 4 {
		t.Fatalf("intent.AttemptCount = %d, want 4", intent.AttemptCount)
	}
	if intent.ReplayAttemptBaseline != 3 {
		t.Fatalf("intent.ReplayAttemptBaseline = %d, want 3", intent.ReplayAttemptBaseline)
	}
}

// TestClaimBatchQuerySelectsReplayBaseline pins the claim shape: the batch
// claim query must select work.replay_attempt_baseline so the scanner above
// has a column to read.
func TestClaimBatchQuerySelectsReplayBaseline(t *testing.T) {
	t.Parallel()

	if !strings.Contains(reducerqueue.ClaimReducerWorkBatchQuery, "work.replay_attempt_baseline") {
		t.Fatalf("batch claim query must select work.replay_attempt_baseline")
	}
}

// attemptResetZeroPattern matches a SQL assignment in a SET list that resets
// attempt_count to 0 (either directly or inside a CASE ... THEN 0 expression).
// Leading SET / comma / start-of-fragment excludes WHERE/AND predicates like
// "AND work.attempt_count = 0".
var attemptResetZeroPattern = regexp.MustCompile(`(?is)(?:\bSET\s+|,\s*|\A\s*)attempt_count\s*=\s*(?:0\b|CASE\b[^;]*?\bTHEN\s+0\b)`)

// factWorkItemsOrSetListPattern scopes the baseline-reset guard to statements
// touching fact_work_items or bare SET-list fragments (like
// reducerqueue.ReopenSucceededReducerSetClause).
var factWorkItemsOrSetListPattern = regexp.MustCompile(`(?i)(\bfact_work_items\b|^\s*status\s*=\s*'pending'\s*,)`)

// nonFactWorkItemsAttemptTables names non-fact_work_items tables whose own
// attempt_count column has no replay_attempt_baseline column.
var nonFactWorkItemsAttemptTables = regexp.MustCompile(`(?i)\b(?:changed_since_scope_cursor|config_state_drift_repo_reopen_pending|workflow_work_items)\b`)

// flattenStringConcat joins a '+' chain of expressions into one string,
// replacing non-literal operands with a placeholder token so SQL statements
// built with helper constants (such as supply_chain_impact_fanout_reopen.go)
// are inspected as one statement.
func flattenStringConcat(expr ast.Expr) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(node.Value)
		if err != nil {
			return "", false
		}
		return text, true
	case *ast.BinaryExpr:
		if node.Op != token.ADD {
			return "", false
		}
		left, leftOK := flattenStringConcat(node.X)
		right, rightOK := flattenStringConcat(node.Y)
		if !leftOK && !rightOK {
			return "", false
		}
		if !leftOK {
			left = " <expr> "
		}
		if !rightOK {
			right = " <expr> "
		}
		return left + right, true
	default:
		return "", false
	}
}

// replayBaselineResetViolations walks every non-test Go source in files and
// returns "file:line" for every fact_work_items SQL statement or SET-list
// fragment that resets attempt_count to 0 without also writing
// replay_attempt_baseline, plus the count of inspected matching writers.
func replayBaselineResetViolations(t *testing.T, files map[string]string) ([]string, int) {
	t.Helper()
	fset := token.NewFileSet()
	var violations []string
	matched := 0
	for name, src := range files {
		file, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			var text string
			var ok bool
			var pos token.Pos
			switch n := node.(type) {
			case *ast.BinaryExpr:
				if n.Op != token.ADD {
					return true
				}
				text, ok = flattenStringConcat(n)
				pos = n.Pos()
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					return true
				}
				text, ok = flattenStringConcat(n)
				pos = n.Pos()
			default:
				return true
			}
			if !ok {
				return true
			}
			if factWorkItemsOrSetListPattern.MatchString(text) &&
				!nonFactWorkItemsAttemptTables.MatchString(text) &&
				attemptResetZeroPattern.MatchString(text) {
				matched++
				if !strings.Contains(text, "replay_attempt_baseline") {
					violations = append(violations, fset.Position(pos).String())
				}
			}
			// Do not descend into child literals of a flattened '+' chain.
			_, isBin := node.(*ast.BinaryExpr)
			return !isBin
		})
	}
	sort.Strings(violations)
	return violations, matched
}

// TestEveryReducerAttemptResetAlsoResetsReplayBaseline is the module-wide
// census guard against future drift: every production SQL writer across
// go/internal/ that resets fact_work_items.attempt_count to 0 in a SET list
// must also reset replay_attempt_baseline in the same statement, so a reopened
// row never inherits a stale baseline that would grant retries it did not earn.
func TestEveryReducerAttemptResetAlsoResetsReplayBaseline(t *testing.T) {
	t.Parallel()

	violations, matched := replayBaselineResetViolations(t, moduleProductionSources(t))
	if matched < 9 {
		t.Fatalf("module scan matched only %d attempt_count=0 writers, want at least 9 (guard regex may have drifted)", matched)
	}
	if len(violations) > 0 {
		t.Fatalf("fact_work_items writers reset attempt_count to 0 without resetting replay_attempt_baseline (#11184):\n  %s",
			strings.Join(violations, "\n  "))
	}

	resets := map[string]string{
		"reducerqueue.ReopenSucceededReducerSetClause":                  reducerqueue.ReopenSucceededReducerSetClause(telemetry.RequeueReasonMaintenanceReopen),
		"reducerqueue.ScheduleCrossScopeMaterializationReplayQuery":     reducerqueue.ScheduleCrossScopeMaterializationReplayQuery,
		"reducerqueue.ScheduleWorkloadMaterializationDigestReplayQuery": reducerqueue.ScheduleWorkloadMaterializationDigestReplayQuery,
		"reducerqueue.RetouchReducerWorkItemQuery":                      reducerqueue.RetouchReducerWorkItemQuery,
		"reducerqueue.ScheduleWorkloadMaterializationFencedReplayQuery": reducerqueue.ScheduleWorkloadMaterializationFencedReplayQuery,
		"reopenSupplyChainImpactHolderQuery()":                          supplyfanout.ReopenSupplyChainImpactHolderQuery(),
		"reducerqueue.ServiceCatalogRuntimeRetriggerCTEs":               reducerqueue.ServiceCatalogRuntimeRetriggerCTEs,
	}
	for name, statement := range resets {
		if !strings.Contains(statement, "attempt_count") {
			t.Fatalf("%s does not touch attempt_count, census is stale", name)
		}
		if !strings.Contains(statement, "replay_attempt_baseline") {
			t.Fatalf("%s resets attempt_count without resetting replay_attempt_baseline", name)
		}
	}
}

// TestReplayBaselineResetGuardBitesOnPlantedWriters proves the module-wide
// #11184 guard fails on planted single-literal, concatenated CASE, and bare
// SET-list writers that omit replay_attempt_baseline, while accepting stamped
// twins, WHERE predicates, and non-fact_work_items tables.
func TestReplayBaselineResetGuardBitesOnPlantedWriters(t *testing.T) {
	t.Parallel()

	planted := map[string]string{
		"planted.go": "package planted\n" +
			"const direct = `UPDATE fact_work_items SET status = 'pending', attempt_count = 0 WHERE work_item_id = $1`\n" +
			"const cond = `UPDATE fact_work_items SET attempt_count = CASE WHEN ` + pred + ` THEN 0 ELSE attempt_count END`\n" +
			"const setList = `status = 'pending',\n    attempt_count = 0,\n    updated_at = $1`\n",
	}
	violations, matched := replayBaselineResetViolations(t, planted)
	if matched != 3 || len(violations) != 3 {
		t.Fatalf("guard matched=%d violations=%d (%v), want 3/3", matched, len(violations), violations)
	}

	clean := map[string]string{
		"clean.go": "package clean\n" +
			"const direct = `UPDATE fact_work_items SET status = 'pending', attempt_count = 0, replay_attempt_baseline = 0 WHERE work_item_id = $1`\n" +
			"const cond = `UPDATE fact_work_items SET attempt_count = CASE WHEN ` + pred + ` THEN 0 ELSE attempt_count END, replay_attempt_baseline = CASE WHEN ` + pred + ` THEN 0 ELSE replay_attempt_baseline END`\n" +
			"const setList = `status = 'pending',\n    attempt_count = 0,\n    replay_attempt_baseline = 0`\n" +
			"const predicateOnly = `UPDATE fact_work_items SET status = 'retired' WHERE status = 'pending' AND work.attempt_count = 0`\n" +
			"const otherTable = `UPDATE changed_since_scope_cursor SET attempt_count = 0 WHERE scope_id = $1`\n" +
			"const reopenPending = `UPDATE config_state_drift_repo_reopen_pending SET attempt_count = CASE WHEN a <> b THEN 0 ELSE attempt_count END`\n",
	}
	if got, _ := replayBaselineResetViolations(t, clean); len(got) != 0 {
		t.Fatalf("guard flagged stamped or out-of-scope writers: %v", got)
	}
}
