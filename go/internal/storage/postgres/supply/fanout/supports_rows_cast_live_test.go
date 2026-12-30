// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// The live half of the #11780 cast-once proof. The writer's in-memory supports
// upsert used to cast the payload in a subquery the planner flattens, so the plan
// inlined (t.payload)::jsonb into every payload reference and re-parsed each row's
// payload about 49 times. This proof reads the planner's own output (EXPLAIN
// VERBOSE) for the shipped statement and for the per-reference render, then shows
// both statements leave the same supports, column for column, and that each
// one's write-on-change guard accepts the other's rows as unchanged.

// perReferencePayloadCast matches a payload column cast to jsonb inside a plan
// node's Output list, for example (t.payload)::jsonb: the cast the planner inlines
// into every reference once the casting subquery is flattened.
var perReferencePayloadCast = regexp.MustCompile(`\(\w+\.payload\)::jsonb\b`)

// castOnceRowCount is the number of in-memory rows each statement writes. It is
// small on purpose: the proof is about plan shape and row identity, not speed.
const castOnceRowCount = 120

func TestSupplyChainImpactSupportsRowsCastOnceLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	args := castOnceArgs(t, castOnceRowCount, -1)
	shipped := fanout.ProofSupportRowsUpsertSQL()
	perReference := fanout.ProofSupportRowsUpsertSQLCastPerReference()

	// The plan: the shipped statement casts no payload per reference, and the
	// per-reference render (the seeded violation) does, many times.
	shippedPlan := castOnceExplain(t, ctx, db, shipped, args)
	if n := len(perReferencePayloadCast.FindAllString(shippedPlan, -1)); n != 0 {
		t.Fatalf("the shipped plan casts the payload per reference %d times, want 0:\n%s", n, shippedPlan)
	}
	if n := strings.Count(shippedPlan, "fact.payload"); n < 40 {
		t.Fatalf("the shipped plan references fact.payload %d times, want at least 40: the projection lost its payload columns", n)
	}
	if !strings.Contains(shippedPlan, "jsonb[]") {
		t.Fatalf("the shipped plan does not cast the payload array to jsonb[]:\n%s", shippedPlan)
	}
	legacyPlan := castOnceExplain(t, ctx, db, perReference, args)
	legacyCasts := len(perReferencePayloadCast.FindAllString(legacyPlan, -1))
	if legacyCasts < 40 {
		t.Fatalf("the per-reference render casts the payload %d times in its plan, want at least 40: the plan guard cannot bite", legacyCasts)
	}
	t.Logf("per-reference payload casts in the plan: shipped 0, per-reference render %d", legacyCasts)

	// The rows: the per-reference statement writes the baseline, the shipped one
	// writes the same rows, and each guard sees the other's rows as unchanged.
	if n := castOnceUpsert(t, ctx, db, perReference, args); n != castOnceRowCount {
		t.Fatalf("the per-reference upsert returned %d rows, want %d inserted", n, castOnceRowCount)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE supports_cast_per_reference AS SELECT * FROM supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("copy the per-reference supports: %v", err)
	}
	if n := castOnceUpsert(t, ctx, db, shipped, args); n != 0 {
		t.Fatalf("the shipped upsert rewrote %d of the per-reference rows, want 0: the guard sees a difference", n)
	}
	castOnceClear(t, ctx, db)
	if n := castOnceUpsert(t, ctx, db, shipped, args); n != castOnceRowCount {
		t.Fatalf("the shipped upsert returned %d rows, want %d inserted", n, castOnceRowCount)
	}
	if extra, missing := castOnceDiff(t, ctx, db); extra != 0 || missing != 0 {
		t.Fatalf("the shipped rows differ from the per-reference rows: %d only in shipped, %d only in per-reference, want 0 and 0", extra, missing)
	}
	if n := castOnceUpsert(t, ctx, db, perReference, args); n != 0 {
		t.Fatalf("the per-reference upsert rewrote %d of the shipped rows, want 0", n)
	}

	// Seeded violation: one changed payload must show in both directions.
	castOnceClear(t, ctx, db)
	if n := castOnceUpsert(t, ctx, db, shipped, castOnceArgs(t, castOnceRowCount, 7)); n != castOnceRowCount {
		t.Fatalf("the planted upsert returned %d rows, want %d", n, castOnceRowCount)
	}
	if extra, missing := castOnceDiff(t, ctx, db); extra != 1 || missing != 1 {
		t.Fatalf("a changed payload showed %d and %d differing rows, want 1 and 1: the comparison cannot bite", extra, missing)
	}
}

// castOnceArgs builds the six parallel arrays the in-memory upsert binds, one
// element per row in fact id order. Payloads vary every key a derived column reads
// and carry raw JSON text that jsonb normalizes (spacing, a duplicate key, escapes,
// a long decimal), so both statements must parse the same text the same way. The
// row at planted (or none when negative) gets a different payload.
func castOnceArgs(t *testing.T, n, planted int) []any {
	t.Helper()
	columns := make([][]string, 6)
	for i := range columns {
		columns[i] = make([]string, n)
	}
	for g := 0; g < n; g++ {
		payload := map[string]any{
			"cve_id":            fmt.Sprintf("CVE-2026-%04d", g),
			"advisory_id":       fmt.Sprintf("GHSA-%d", g),
			"package_id":        fmt.Sprintf("pkg:npm/p%d", g%7),
			"ecosystem":         []string{"NPM", "npm", "Deb"}[g%3],
			"impact_status":     "affected_exact",
			"priority_score":    (g * 7) % 100,
			"priority_bucket":   "high",
			"observed_version":  fmt.Sprintf("1.%d", g),
			"match_reason":      "npm_semver_affected_range",
			"detection_profile": "precise",
			"suppression_state": []string{"active", "suppressed"}[g%2],
			"provenance":        map[string]any{"advisory_group_members": []string{fmt.Sprintf("CVE-2026-%d", g)}},
			"pad":               strings.Repeat(fmt.Sprintf("%08x", g), 24),
		}
		if g%4 != 0 {
			payload["repository_id"] = fmt.Sprintf("repository:r%d", g%3)
		}
		if g%2 == 0 {
			payload["subject_digest"] = fmt.Sprintf("sha256:%d", g)
		}
		if g%6 == 0 {
			payload["image_ref"] = fmt.Sprintf("registry.example/app:%d", g)
		}
		if g%5 == 0 {
			payload["finding_id"] = fmt.Sprintf("finding:%d", g)
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload %d: %v", g, err)
		}
		text := string(raw)
		switch g % 10 {
		case 3:
			text = `{ "cve_id" : "CVE-DUP-1", "package_id":"pkg:npm/dup", "cve_id":"CVE-DUP-2", "epss": 0.000123000 }`
		case 6:
			text = `{"cve_id":"CVE-2026-é\n","package_id":"pkg:npm/\"quoted\"","priority_score":3}`
		case 9:
			text = `{}`
		}
		if g == planted {
			text = `{"cve_id":"CVE-PLANTED","package_id":"pkg:npm/planted"}`
		}
		values := []string{
			fmt.Sprintf("cast-once:%04d", g), "scope:6831:replace-set", "generation:6831:replace-set",
			[]string{"reported", "inferred"}[g%2], fmt.Sprintf("key:%d", g), text,
		}
		for i, value := range values {
			columns[i][g] = value
		}
	}
	args := make([]any, len(columns))
	for i, column := range columns {
		args[i] = array.Of(column)
	}
	return args
}

// castOnceExplain returns the EXPLAIN (VERBOSE) text of statement with args bound.
func castOnceExplain(t *testing.T, ctx context.Context, db *sql.DB, statement string, args []any) string {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (VERBOSE, COSTS OFF) "+statement, args...)
	if err != nil {
		t.Fatalf("explain the supports upsert: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan a plan line: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the plan: %v", err)
	}
	return strings.Join(lines, "\n")
}

// castOnceUpsert runs statement with args and returns how many rows it
// inserted or rewrote (one RETURNING row each).
func castOnceUpsert(t *testing.T, ctx context.Context, db *sql.DB, statement string, args []any) int {
	t.Helper()
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		t.Fatalf("run the supports upsert: %v", err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the supports upsert: %v", err)
	}
	return n
}

// castOnceClear empties the supports table.
func castOnceClear(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `DELETE FROM supply_chain_impact_finding_supports`); err != nil {
		t.Fatalf("clear supports: %v", err)
	}
}

// castOnceDiff returns the rows only the supports table holds and the rows only
// the per-reference baseline holds, every column compared.
func castOnceDiff(t *testing.T, ctx context.Context, db *sql.DB) (extra, missing int) {
	t.Helper()
	if err := db.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM (SELECT * FROM supply_chain_impact_finding_supports EXCEPT ALL SELECT * FROM supports_cast_per_reference) a),
       (SELECT count(*) FROM (SELECT * FROM supports_cast_per_reference EXCEPT ALL SELECT * FROM supply_chain_impact_finding_supports) b)`).Scan(&extra, &missing); err != nil {
		t.Fatalf("compare the supports: %v", err)
	}
	return extra, missing
}
