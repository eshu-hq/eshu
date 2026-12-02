// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11992 disposable PostgreSQL 18 proof that generationTransitionsQuery computes the top-5 scope_generations rows in a MATERIALIZED CTE via top-N heapsort before joining ingestion_scopes under both force_custom_plan and force_generic_plan (no quicksort and no ingestion_scopes join before Limit), with ordered row equality and symmetric EXCEPT ALL 0/0 against the legacy join-before-limit SQL; isolated schema per test
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// legacyGenerationTransitionsQuery is the pre-#11992 join-before-limit SQL
// retained as an exact differential oracle against generationTransitionsQuery.
const legacyGenerationTransitionsQuery = `
SELECT generation.scope_id,
       generation.generation_id,
       generation.status,
       generation.trigger_kind,
       COALESCE(generation.freshness_hint, '') AS freshness_hint,
       generation.observed_at,
       generation.activated_at,
       generation.superseded_at,
       COALESCE(scope.active_generation_id, '') AS current_active_generation_id
FROM scope_generations AS generation
JOIN ingestion_scopes AS scope
  ON scope.scope_id = generation.scope_id
WHERE generation.status IN ('active', 'superseded')
   OR generation.activated_at IS NOT NULL
   OR generation.superseded_at IS NOT NULL
ORDER BY COALESCE(generation.superseded_at, generation.activated_at, generation.ingested_at, generation.observed_at) DESC,
         generation.scope_id ASC,
         generation.generation_id ASC
LIMIT 5
`

type generationTransitionRow struct {
	ScopeID                   string
	GenerationID              string
	Status                    string
	TriggerKind               string
	FreshnessHint             string
	ObservedAt                time.Time
	ActivatedAt               sql.NullTime
	SupersededAt              sql.NullTime
	CurrentActiveGenerationID string
}

// TestGenerationTransitionsMatchesLegacyAndUsesTopNHeapsortLive proves #11992
// against disposable PostgreSQL 18:
//
//  1. On a 500-scope / 2,000+ generation fixture spanning active, superseded,
//     pending, and failed rows, every COALESCE fallback branch, NULL and
//     non-NULL freshness_hint / active_generation_id values, and an 8-way
//     timestamp tie across the LIMIT 5 cutoff, generationTransitionsQuery
//     returns the exact same ordered 5 rows and 0/0 symmetric EXCEPT ALL as
//     the legacy join-before-limit SQL, and listGenerationTransitions decodes
//     them cleanly.
//  2. Under both force_custom_plan and force_generic_plan, EXPLAIN (ANALYZE,
//     BUFFERS) computes top_generations via top-N heapsort (never quicksort)
//     before probing ingestion_scopes by primary key for the 5 winners.
func TestGenerationTransitionsMatchesLegacyAndUsesTopNHeapsortLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #11992 generation transitions live proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	seedGenerationTransitionsFixture(ctx, t, conn)

	gotRewritten := scanGenerationTransitionRows(ctx, t, conn, generationTransitionsQuery)
	gotLegacy := scanGenerationTransitionRows(ctx, t, conn, legacyGenerationTransitionsQuery)
	if len(gotRewritten) != 5 {
		t.Fatalf("rewritten row count = %d, want 5", len(gotRewritten))
	}
	if !reflect.DeepEqual(gotRewritten, gotLegacy) {
		t.Fatalf("ordered row mismatch:\nrewritten: %#v\nlegacy:    %#v", gotRewritten, gotLegacy)
	}

	// Verify exact top-5 tie-break winners from the fixture intent:
	// tie-scope-a beats tie-scope-b beats tie-scope-c, with generation_id ASC
	// breaking same-scope ties, while pending/failed rows with NULL
	// activated_at and superseded_at are excluded even with newer timestamps.
	wantIDs := []string{
		"tie-scope-a/tie-gen-a-01",
		"tie-scope-a/tie-gen-a-02",
		"tie-scope-b/tie-gen-b-01",
		"tie-scope-b/tie-gen-b-02",
		"tie-scope-c/tie-gen-c-01",
	}
	for i, want := range wantIDs {
		got := gotRewritten[i].ScopeID + "/" + gotRewritten[i].GenerationID
		if got != want {
			t.Fatalf("row[%d] = %s, want %s", i, got, want)
		}
	}

	var onlyRewritten, onlyLegacy int64
	diffQuery := fmt.Sprintf(`
WITH rewritten AS (%s),
     legacy AS (%s)
SELECT
  (SELECT COUNT(*) FROM (SELECT * FROM rewritten EXCEPT ALL SELECT * FROM legacy) AS a),
  (SELECT COUNT(*) FROM (SELECT * FROM legacy EXCEPT ALL SELECT * FROM rewritten) AS b)`,
		generationTransitionsQuery, legacyGenerationTransitionsQuery)
	if err := conn.QueryRowContext(ctx, diffQuery).Scan(&onlyRewritten, &onlyLegacy); err != nil {
		t.Fatalf("symmetric EXCEPT ALL check: %v", err)
	}
	if onlyRewritten != 0 || onlyLegacy != 0 {
		t.Fatalf("symmetric EXCEPT ALL = %d/%d, want 0/0", onlyRewritten, onlyLegacy)
	}

	snapshots, err := listGenerationTransitions(ctx, sqlConnQueryer{conn: conn})
	if err != nil {
		t.Fatalf("listGenerationTransitions() error = %v", err)
	}
	if len(snapshots) != 5 {
		t.Fatalf("listGenerationTransitions() len = %d, want 5", len(snapshots))
	}
	for i, want := range wantIDs {
		got := snapshots[i].ScopeID + "/" + snapshots[i].GenerationID
		if got != want {
			t.Fatalf("snapshot[%d] = %s, want %s", i, got, want)
		}
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			assertGenerationTransitionsPlan(ctx, t, conn, mode)
		})
	}
}

func seedGenerationTransitionsFixture(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed generation transitions fixture: %v\n%s", err, query)
		}
	}

	// Anchor fixture timestamps ahead of NOW() so bootstrap-seeded genesis
	// rows (timestamped at NOW()) stay in the table as real background data
	// without displacing the controlled top-5 tie boundary.
	base := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)

	// 500 background scopes with 2,000 generations across active, superseded,
	// pending, and failed statuses plus repeated timestamps.
	exec(`
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at,
  status, active_generation_id, payload
)
SELECT 'bg-scope-' || lpad(i::text, 4, '0'),
       'repository', 'git', 'repo-' || i,
       'git', 'part-' || (i % 16), $1, $1,
       'active',
       CASE WHEN i % 10 = 0 THEN NULL ELSE 'bg-gen-' || lpad(i::text, 5, '0') END,
       '{}'::jsonb
FROM generate_series(1, 500) AS i`, base)

	exec(`
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, freshness_hint,
  observed_at, ingested_at, status, activated_at, superseded_at, payload
)
SELECT 'bg-gen-' || lpad(i::text, 5, '0'),
       'bg-scope-' || lpad(((i - 1) % 500 + 1)::text, 4, '0'),
       CASE WHEN i % 2 = 0 THEN 'snapshot' ELSE 'webhook' END,
       CASE WHEN i % 5 = 0 THEN NULL ELSE 'hint-' || i END,
       $1::timestamptz + ((i / 4) * interval '1 second'),
       $1::timestamptz + (((i / 4) + 1) * interval '1 second'),
       CASE
         WHEN i <= 500 THEN 'active'
         WHEN i % 3 = 0 THEN 'superseded'
         WHEN i % 3 = 1 THEN 'pending'
         ELSE 'failed'
       END,
       CASE
         WHEN i <= 500 OR i % 3 = 0 THEN $1::timestamptz + (((i / 3) + 2) * interval '1 second')
         ELSE NULL
       END,
       CASE
         WHEN i > 500 AND i % 3 = 0 THEN $1::timestamptz + (((i / 2) + 5) * interval '1 second')
         ELSE NULL
       END,
       '{}'::jsonb
FROM generate_series(1, 2000) AS i`, base)

	// Tie-break scopes at the top of the ordering: 4 scopes, one with NULL
	// active_generation_id, hosting 8 tied qualifying rows across all COALESCE
	// timestamp arms plus 2 newer-timestamp excluded rows (pending/failed with
	// NULL activated_at and superseded_at).
	tieAt := base.Add(48 * time.Hour)
	newerExcludedAt := base.Add(72 * time.Hour)

	for _, sc := range []struct {
		id     string
		active any
	}{
		{"tie-scope-a", "tie-gen-a-01"},
		{"tie-scope-b", nil},
		{"tie-scope-c", "tie-gen-c-01"},
		{"tie-scope-d", "tie-gen-d-01"},
	} {
		exec(`
INSERT INTO ingestion_scopes (
  scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at,
  status, active_generation_id, payload
) VALUES ($1, 'repository', 'git', $1, 'git', 'tie', $2, $2, 'active', $3, '{}'::jsonb)`,
			sc.id, base, sc.active)
	}

	type tieGen struct {
		scopeID      string
		genID        string
		status       string
		hint         any
		observedAt   time.Time
		ingestedAt   time.Time
		activatedAt  any
		supersededAt any
	}
	tieRows := []tieGen{
		// Top-5 winners (all resolve transition_at == tieAt):
		// 1. active with NULL activated_at/superseded_at -> falls back to ingested_at; NULL freshness_hint.
		{"tie-scope-a", "tie-gen-a-01", "active", nil, tieAt.Add(-time.Minute), tieAt, nil, nil},
		// 2. superseded with superseded_at == tieAt (overrides activated_at/ingested_at).
		{"tie-scope-a", "tie-gen-a-02", "superseded", "superseded hint", tieAt.Add(-3 * time.Minute), tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt},
		// 3. pending with non-NULL activated_at == tieAt (included via OR activated_at IS NOT NULL); scope has NULL active_generation_id.
		{"tie-scope-b", "tie-gen-b-01", "pending", "activated pending", tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt, nil},
		// 4. failed with non-NULL superseded_at == tieAt (included via OR superseded_at IS NOT NULL).
		{"tie-scope-b", "tie-gen-b-02", "failed", nil, tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), nil, tieAt},
		// 5. active with activated_at == tieAt.
		{"tie-scope-c", "tie-gen-c-01", "active", "active c", tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt, nil},
		// Tied at tieAt but cut off by LIMIT 5 via (scope_id ASC, generation_id ASC):
		{"tie-scope-c", "tie-gen-c-02", "superseded", "cut c2", tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt.Add(-30 * time.Second), tieAt},
		{"tie-scope-d", "tie-gen-d-01", "active", "cut d1", tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt, nil},
		{"tie-scope-d", "tie-gen-d-02", "superseded", "cut d2", tieAt.Add(-2 * time.Minute), tieAt.Add(-time.Minute), tieAt.Add(-30 * time.Second), tieAt},
		// Excluded rows: newer timestamps, but pending/failed with NULL activated_at and superseded_at.
		{"tie-scope-a", "excluded-pending", "pending", "excluded", newerExcludedAt, newerExcludedAt, nil, nil},
		{"tie-scope-a", "excluded-failed", "failed", "excluded", newerExcludedAt, newerExcludedAt, nil, nil},
	}
	for _, r := range tieRows {
		exec(`
INSERT INTO scope_generations (
  generation_id, scope_id, trigger_kind, freshness_hint,
  observed_at, ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', $3, $4, $5, $6, $7, $8, '{}'::jsonb)`,
			r.genID, r.scopeID, r.hint, r.observedAt, r.ingestedAt, r.status, r.activatedAt, r.supersededAt)
	}

	exec(`ANALYZE ingestion_scopes`)
	exec(`ANALYZE scope_generations`)
}

func scanGenerationTransitionRows(ctx context.Context, t *testing.T, conn *sql.Conn, query string) []generationTransitionRow {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("query generation transitions: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []generationTransitionRow
	for rows.Next() {
		var r generationTransitionRow
		if err := rows.Scan(
			&r.ScopeID,
			&r.GenerationID,
			&r.Status,
			&r.TriggerKind,
			&r.FreshnessHint,
			&r.ObservedAt,
			&r.ActivatedAt,
			&r.SupersededAt,
			&r.CurrentActiveGenerationID,
		); err != nil {
			t.Fatalf("scan generation transition row: %v", err)
		}
		r.ObservedAt = r.ObservedAt.UTC()
		if r.ActivatedAt.Valid {
			r.ActivatedAt.Time = r.ActivatedAt.Time.UTC()
		}
		if r.SupersededAt.Valid {
			r.SupersededAt.Time = r.SupersededAt.Time.UTC()
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate generation transition rows: %v", err)
	}
	return out
}

func assertGenerationTransitionsPlan(ctx context.Context, t *testing.T, conn *sql.Conn, mode string) {
	t.Helper()
	if _, err := conn.ExecContext(ctx, `SELECT set_config('plan_cache_mode', $1, false)`, mode); err != nil {
		t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
	}
	if _, err := conn.ExecContext(ctx, `PREPARE gen_transitions_probe AS `+generationTransitionsQuery); err != nil {
		t.Fatalf("prepare (%s): %v", mode, err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `DEALLOCATE gen_transitions_probe`)
	}()

	var rawJSON string
	if err := conn.QueryRowContext(ctx, `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE gen_transitions_probe`).Scan(&rawJSON); err != nil {
		t.Fatalf("explain json (%s): %v", mode, err)
	}
	textRows, err := conn.QueryContext(ctx, `EXPLAIN (ANALYZE, BUFFERS) EXECUTE gen_transitions_probe`)
	if err != nil {
		t.Fatalf("explain text (%s): %v", mode, err)
	}
	var textLines []string
	for textRows.Next() {
		var line string
		if err := textRows.Scan(&line); err != nil {
			_ = textRows.Close()
			t.Fatalf("scan explain text (%s): %v", mode, err)
		}
		textLines = append(textLines, line)
	}
	_ = textRows.Close()
	planText := strings.Join(textLines, "\n")
	t.Logf("%s EXPLAIN (ANALYZE, BUFFERS):\n%s", mode, planText)

	var explained []struct {
		Plan map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &explained); err != nil || len(explained) != 1 {
		t.Fatalf("decode explain json (%s): %v", mode, err)
	}
	root := explained[0].Plan
	if rows, _ := root["Actual Rows"].(float64); rows != 5 {
		t.Fatalf("%s root Actual Rows = %.0f, want 5\n%s", mode, rows, planText)
	}

	var (
		sawTopCTE          bool
		sawTopNHeapsort    bool
		sawScopeIndexProbe bool
	)
	var walk func(node map[string]any, insideTopCTE bool)
	walk = func(node map[string]any, insideTopCTE bool) {
		inCTE := insideTopCTE
		if subplan, _ := node["Subplan Name"].(string); subplan == "CTE top_generations" {
			sawTopCTE = true
			inCTE = true
		}
		nodeType, _ := node["Node Type"].(string)
		relName, _ := node["Relation Name"].(string)

		if nodeType == "Sort" {
			method, _ := node["Sort Method"].(string)
			if method != "top-N heapsort" {
				t.Fatalf("%s Sort node used %q (in top_generations=%v), want top-N heapsort (not quicksort):\n%s", mode, method, inCTE, planText)
			}
			if inCTE {
				sawTopNHeapsort = true
			}
		}
		if inCTE && relName == "ingestion_scopes" {
			t.Fatalf("%s CTE top_generations must not scan ingestion_scopes before LIMIT 5:\n%s", mode, planText)
		}
		if !inCTE && relName == "ingestion_scopes" {
			if nodeType == "Seq Scan" {
				t.Fatalf("%s outer join must probe ingestion_scopes by PK index, not Seq Scan:\n%s", mode, planText)
			}
			if nodeType == "Index Scan" || nodeType == "Index Only Scan" {
				sawScopeIndexProbe = true
			}
		}

		children, _ := node["Plans"].([]any)
		for _, child := range children {
			if childNode, ok := child.(map[string]any); ok {
				walk(childNode, inCTE)
			}
		}
	}
	walk(root, false)

	if !sawTopCTE {
		t.Fatalf("%s plan missing CTE top_generations subplan:\n%s", mode, planText)
	}
	if !sawTopNHeapsort {
		t.Fatalf("%s plan missing top-N heapsort inside CTE top_generations:\n%s", mode, planText)
	}
	if !sawScopeIndexProbe {
		t.Fatalf("%s plan missing outer ingestion_scopes PK index probe:\n%s", mode, planText)
	}
}
