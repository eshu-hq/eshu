// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package trustchain

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// secretsIAMScalePlan carries the parsed JSON plan plus the text plan
// of the same generic-plan statement for logging and assertions.
type secretsIAMScalePlan struct {
	Root          map[string]any
	Text          string
	SharedBuffers int64
	LimitingNode  string
}

// setSecretsIAMScalePlanCacheMode sets plan_cache_mode explicitly on the
// single pooled test connection, logs the active value read back from
// PostgreSQL, and returns a cleanup that resets plan_cache_mode.
func setSecretsIAMScalePlanCacheMode(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	phase string,
	mode string,
) func() {
	t.Helper()
	if _, err := db.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("%s: set plan_cache_mode=%s: %v", phase, mode, err)
	}
	var active string
	if err := db.QueryRowContext(ctx, "SHOW plan_cache_mode").Scan(&active); err != nil {
		t.Fatalf("%s: show plan_cache_mode: %v", phase, err)
	}
	t.Logf("%s: plan_cache_mode=%s", phase, active)
	return func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := db.ExecContext(resetCtx, "RESET plan_cache_mode"); err != nil {
			t.Errorf("%s: reset plan_cache_mode: %v", phase, err)
		}
	}
}

// explainSecretsIAMScaleGenericPlan prepares statement on an isolated
// connection under plan_cache_mode = force_generic_plan, executes it six
// times, then captures both the JSON and text EXPLAIN (ANALYZE, BUFFERS)
// plans from EXECUTE so rows examined, buffer counts, and the limiting
// node reflect the generic plan rather than a custom plan. The JSON and
// text captures are two distinct EXECUTE executions on the immutable
// seeded fixture: every metric asserted on (rows examined, shared
// buffers, limiting node) comes from the JSON execution, while the text
// plan from the second execution is logged only for its plan shape, so
// its per-node timings and buffers can differ slightly from the JSON
// run and must not be read as the same execution's numbers.
func explainSecretsIAMScaleGenericPlan(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	stmtName string,
	statement string,
	paramTypes string,
	executeArgs string,
) secretsIAMScalePlan {
	t.Helper()

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire connection for %s generic explain: %v", stmtName, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("set plan_cache_mode=force_generic_plan for %s: %v", stmtName, err)
	}
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET plan_cache_mode"); resetErr != nil {
			t.Errorf("reset plan_cache_mode after %s: %v", stmtName, resetErr)
		}
	}()

	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" ("+paramTypes+") AS "+statement); err != nil {
		t.Fatalf("prepare %s generic explain: %v", stmtName, err)
	}
	defer func() {
		deallocCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(deallocCtx, "DEALLOCATE "+stmtName)
	}()

	execute := "EXECUTE " + stmtName + "(" + executeArgs + ")"
	for range 6 {
		if _, err := conn.ExecContext(ctx, execute); err != nil {
			t.Fatalf("warmup execute %s under force_generic_plan: %v", stmtName, err)
		}
	}

	var rawPlan []byte
	rows, err := conn.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+execute)
	if err != nil {
		t.Fatalf("explain %s generic plan (json): %v", stmtName, err)
	}
	for rows.Next() {
		var chunk []byte
		if err := rows.Scan(&chunk); err != nil {
			_ = rows.Close()
			t.Fatalf("scan %s json plan: %v", stmtName, err)
		}
		rawPlan = append(rawPlan, chunk...)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("read %s json plan: %v", stmtName, err)
	}
	_ = rows.Close()

	var parsed []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal(rawPlan, &parsed); err != nil {
		t.Fatalf("parse %s json plan: %v", stmtName, fmt.Errorf("unmarshal explain json: %w", err))
	}
	if len(parsed) != 1 || parsed[0].Plan == nil {
		t.Fatalf("%s json plan has %d roots, want 1", stmtName, len(parsed))
	}
	plan := secretsIAMScalePlan{Root: parsed[0].Plan}
	plan.SharedBuffers = int64(planNumber(plan.Root, "Shared Hit Blocks") +
		planNumber(plan.Root, "Shared Read Blocks"))
	plan.LimitingNode = secretsIAMScaleLimitingNode(plan.Root)

	t.Logf("%s: text plan below is a second EXECUTE execution; asserted metrics come from the first (JSON) EXECUTE execution", stmtName)
	planText, err := readSecretsIAMScalePlanLines(ctx, conn, "EXPLAIN (ANALYZE, BUFFERS) "+execute)
	if err != nil {
		t.Fatalf("explain %s generic plan (text): %v", stmtName, err)
	}
	plan.Text = planText
	if !strings.Contains(plan.Text, postgres.SecretsIAMTrustChainExpansionIndexName) {
		t.Fatalf("%s generic plan does not use %s:\n%s",
			stmtName, postgres.SecretsIAMTrustChainExpansionIndexName, plan.Text)
	}
	return plan
}

// explainSecretsIAMScaleBefore logs the frozen pre-fix statement's
// generic plan under statement_timeout = 120s. If EXPLAIN (ANALYZE,
// BUFFERS) exceeds 120s, it logs the plain generic EXPLAIN instead so
// the before plan is always recorded.
func explainSecretsIAMScaleBefore(
	ctx context.Context,
	t *testing.T,
	db *sql.DB,
	label string,
	stmtName string,
	anchors secretsIAMTrustChainAnchors,
	cursorObservedAt *time.Time,
	cursorFactID string,
) {
	t.Helper()

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("%s: acquire connection for before explain: %v", label, err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("%s: set plan_cache_mode=force_generic_plan for before explain: %v", label, err)
	}
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET plan_cache_mode"); resetErr != nil {
			t.Errorf("%s: reset plan_cache_mode after before explain: %v", label, resetErr)
		}
	}()

	if _, err := conn.ExecContext(ctx, "SET statement_timeout = '120s'"); err != nil {
		t.Fatalf("%s: set statement_timeout for before explain: %v", label, err)
	}
	defer func() {
		resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, resetErr := conn.ExecContext(resetCtx, "RESET statement_timeout"); resetErr != nil {
			t.Errorf("%s: reset statement_timeout after before explain: %v", label, resetErr)
		}
	}()

	const beforeParamTypes = "text[], text[], text[], text[], text[], text[], text[], text[], timestamptz, text, int"
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" ("+beforeParamTypes+") AS "+secretsIAMScaleBeforeStatement); err != nil {
		t.Fatalf("%s: prepare before explain: %v", label, err)
	}
	defer func() {
		deallocCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = conn.ExecContext(deallocCtx, "DEALLOCATE "+stmtName)
	}()

	execute := "EXECUTE " + stmtName + "(" + secretsIAMScaleBeforeExecuteArgs(anchors, cursorObservedAt, cursorFactID) + ")"
	planText, err := readSecretsIAMScalePlanLines(ctx, conn, "EXPLAIN (ANALYZE, BUFFERS) "+execute)
	if err == nil {
		t.Logf("%s: before statement generic EXPLAIN (ANALYZE, BUFFERS):\n%s", label, planText)
		return
	}
	if !isSecretsIAMScaleStatementTimeout(err) {
		t.Fatalf("%s: explain before statement: %v", label, err)
	}
	plainText, plainErr := readSecretsIAMScalePlanLines(ctx, conn, "EXPLAIN "+execute)
	if plainErr != nil {
		t.Fatalf("%s: plain explain before statement after timeout: %v", label, plainErr)
	}
	t.Logf("%s: before statement EXPLAIN (ANALYZE, BUFFERS) exceeded statement_timeout=120s; plain generic EXPLAIN:\n%s",
		label, plainText)
}

func readSecretsIAMScalePlanLines(
	ctx context.Context,
	conn *sql.Conn,
	query string,
) (string, error) {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return "", fmt.Errorf("run explain query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var text strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return "", fmt.Errorf("scan explain line: %w", err)
		}
		text.WriteString(line)
		text.WriteString("\n")
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("read explain lines: %w", err)
	}
	return text.String(), nil
}

func secretsIAMScaleBeforeExecuteArgs(
	anchors secretsIAMTrustChainAnchors,
	cursorObservedAt *time.Time,
	cursorFactID string,
) string {
	cursorTS := "NULL::timestamptz"
	if cursorObservedAt != nil {
		cursorTS = "TIMESTAMPTZ '" + cursorObservedAt.UTC().Format(time.RFC3339Nano) + "'"
	}
	quotedCursorID := "'" + strings.ReplaceAll(cursorFactID, "'", "''") + "'"
	return strings.Join([]string{
		secretsIAMScaleTextArrayLiteral(factsidentity.SecretsIAMFactKinds()),
		secretsIAMScaleTextArrayLiteral(anchors.serviceAccountJoinKeys.values()),
		secretsIAMScaleTextArrayLiteral(anchors.roleARNs.values()),
		secretsIAMScaleTextArrayLiteral(anchors.webIdentitySubjectFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.vaultPolicyJoinKeys.values()),
		secretsIAMScaleTextArrayLiteral(anchors.vaultKVPathFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.gcpPrincipalFingerprints.values()),
		secretsIAMScaleTextArrayLiteral(anchors.gcpServiceAccountEmailDigests.values()),
		cursorTS,
		quotedCursorID,
		strconv.Itoa(pgshared.ListFactsByKindPageSize),
	}, ", ")
}

// secretsIAMScaleRowsExamined sums rows examined over every partial-index
// scan subtree. For a plain Index Scan or Index Only Scan, it sums
// (actual rows + rows removed by filter + rows removed by index recheck)
// multiplied by actual loops because PostgreSQL reports per-loop averages.
// For a Bitmap Heap Scan wrapping one or more target Bitmap Index Scan
// nodes, every exact-bitmap Filter row is already counted in the child
// Bitmap Index Scan's Actual Rows, whereas a lossy bitmap's Recheck rows
// come from extra heap tuples on lossy pages not counted by the index
// scan. Taking max(childBitmapIndexRows, heapTotal) per Bitmap Heap Scan
// subtree is exact for both exact and lossy bitmaps and never undercounts
// index work under an early LIMIT or BitmapAnd.
func secretsIAMScaleRowsExamined(t *testing.T, plan secretsIAMScalePlan) int64 {
	t.Helper()
	var walk func(node map[string]any) (bool, int64)
	walk = func(node map[string]any) (bool, int64) {
		isTarget := false
		var ownRows int64
		if indexName, _ := node["Index Name"].(string); indexName == postgres.SecretsIAMTrustChainExpansionIndexName {
			isTarget = true
			loops := maxFloat(planNumber(node, "Actual Loops"), 1)
			perLoop := planNumber(node, "Actual Rows") +
				planNumber(node, "Rows Removed by Filter") +
				planNumber(node, "Rows Removed by Index Recheck")
			ownRows = int64(math.Round(perLoop * loops))
		}
		childHasTarget := false
		var childRows int64
		if children, ok := node["Plans"].([]any); ok {
			for _, child := range children {
				if childNode, ok := child.(map[string]any); ok {
					has, rows := walk(childNode)
					if has {
						childHasTarget = true
						childRows += rows
					}
				}
			}
		}
		if nodeType, _ := node["Node Type"].(string); nodeType == "Bitmap Heap Scan" && childHasTarget && !isTarget {
			loops := maxFloat(planNumber(node, "Actual Loops"), 1)
			heapTotal := int64(math.Round((planNumber(node, "Actual Rows") +
				planNumber(node, "Rows Removed by Filter") +
				planNumber(node, "Rows Removed by Index Recheck")) * loops))
			return true, max(childRows, heapTotal)
		}
		return isTarget || childHasTarget, ownRows + childRows
	}
	hasTarget, examined := walk(plan.Root)
	if !hasTarget {
		t.Fatalf("json plan has no scan node for %s:\n%s",
			postgres.SecretsIAMTrustChainExpansionIndexName, plan.Text)
	}
	return examined
}

// secretsIAMScaleLimitingNode names the plan node with the most self time:
// its own Actual Total Time x loops minus that of its direct children. A
// cumulative measure would always pick the root. Self times are computed
// in wall time: under a Gather or Gather Merge a child's Actual Loops is
// Gather.ActualLoops x (1 + Workers Launched), so its Total Time x loops
// is a worker-sum while the Gather node's own time is wall time. Descending
// through a Gather therefore divides every descendant's worker-sum by the
// per-execution parallel factor (childLoops / gatherLoops), keeping the
// Gather subtraction and children's own self times on the same wall clock.
func secretsIAMScaleLimitingNode(root map[string]any) string {
	limiting := ""
	var slowest float64 = -1
	nodeTime := func(node map[string]any, divisor float64) float64 {
		return planNumber(node, "Actual Total Time") * maxFloat(planNumber(node, "Actual Loops"), 1) / divisor
	}
	childDivisor := func(node map[string]any, child map[string]any, divisor float64) float64 {
		if nodeType, _ := node["Node Type"].(string); nodeType == "Gather" || nodeType == "Gather Merge" {
			gatherLoops := maxFloat(planNumber(node, "Actual Loops"), 1)
			childLoops := maxFloat(planNumber(child, "Actual Loops"), 1)
			return divisor * maxFloat(childLoops/gatherLoops, 1)
		}
		return divisor
	}
	var walk func(node map[string]any, divisor float64)
	walk = func(node map[string]any, divisor float64) {
		self := nodeTime(node, divisor)
		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				self -= nodeTime(childNode, childDivisor(node, childNode, divisor))
			}
		}
		self = maxFloat(self, 0)
		if self > slowest {
			slowest = self
			nodeType, _ := node["Node Type"].(string)
			relation, _ := node["Relation Name"].(string)
			limiting = nodeType
			if relation != "" {
				limiting += " on " + relation
			}
			limiting += " (self " + strconv.FormatFloat(self, 'f', 3, 64) + " ms)"
		}
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode, childDivisor(node, childNode, divisor))
			}
		}
	}
	walk(root, 1)
	return limiting
}

func planNumber(node map[string]any, key string) float64 {
	if value, ok := node[key].(float64); ok {
		return value
	}
	return 0
}

func maxFloat(a float64, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

// secretsIAMScaleLoadWatch samples load1 from /proc/loadavg in full
// mode only, so a timed run on a loaded host fails loudly instead of
// recording budgets against a noisy machine.
type secretsIAMScaleLoadWatch struct {
	enabled bool
	max     float64
	samples int
}

func (w *secretsIAMScaleLoadWatch) sample(t *testing.T, where string) {
	t.Helper()
	if !w.enabled {
		return
	}
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		t.Fatalf("read /proc/loadavg at %s: %v", where, err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		t.Fatalf("parse /proc/loadavg at %s: empty file", where)
	}
	load1, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		t.Fatalf("parse /proc/loadavg at %s: %v", where, err)
	}
	w.samples++
	if load1 > w.max {
		w.max = load1
	}
	t.Logf("load1 at %s: %.2f (max sampled %.2f, budget < %.1f)", where, load1, w.max, secretsIAMScaleMaxLoad1)
	if load1 >= secretsIAMScaleMaxLoad1 {
		t.Fatalf("load1 %.2f at %s reaches the full-mode ceiling %.1f; rerun on a quiet host",
			load1, where, secretsIAMScaleMaxLoad1)
	}
}

func (w *secretsIAMScaleLoadWatch) assertWithin(t *testing.T) {
	t.Helper()
	if !w.enabled {
		return
	}
	if w.samples == 0 {
		t.Fatal("full mode recorded no /proc/loadavg samples")
	}
	if w.max >= secretsIAMScaleMaxLoad1 {
		t.Fatalf("max sampled load1 %.2f reaches the full-mode ceiling %.1f; rerun on a quiet host",
			w.max, secretsIAMScaleMaxLoad1)
	}
}
