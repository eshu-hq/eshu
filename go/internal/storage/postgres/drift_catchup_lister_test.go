// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes
// proves the issue #5593 / #12322 lister: it scans the SAME active
// state_snapshot:* set listActiveStateSnapshotScopes (bootstrap Phase 3.5)
// scans, translated into projector.PendingConfigStateDriftScope, using keyset
// pagination (`scope_id > $1`) bounded by `LIMIT $2`. Also proves the query
// repeats the migration-091 partial index predicate word for word with the
// scope_kind literal inlined (not bound, avoiding forced-generic-plan fallback)
// and without COLLATE "C".
func TestIngestionStoreListActiveStateSnapshotScopesReturnsBoundedPendingScopes(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				{"state_snapshot:s3:hash-2", "gen-state-2"},
				{"state_snapshot:s3:hash-3", "gen-state-3"},
			}},
		},
	}
	store := NewIngestionStore(db)

	scopes, err := store.ListActiveStateSnapshotScopes(context.Background(), "state_snapshot:s3:hash-1", 500)
	if err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}

	want := []projector.PendingConfigStateDriftScope{
		{ScopeID: "state_snapshot:s3:hash-2", GenerationID: "gen-state-2"},
		{ScopeID: "state_snapshot:s3:hash-3", GenerationID: "gen-state-3"},
	}
	if len(scopes) != len(want) {
		t.Fatalf("ListActiveStateSnapshotScopes() = %#v, want %#v", scopes, want)
	}
	for i := range want {
		if scopes[i] != want[i] {
			t.Fatalf("scopes[%d] = %#v, want %#v", i, scopes[i], want[i])
		}
	}

	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "state_snapshot:s3:hash-1" || got[1] != 500 {
		t.Fatalf("query args = %#v, want [%q, 500]", got, "state_snapshot:s3:hash-1")
	}
	query := db.queries[0].query
	if strings.Contains(query, "LIKE") {
		t.Fatalf("query = %q, want no LIKE predicate -- must filter on the indexed scope_kind equality", query)
	}
	if strings.Contains(strings.ToUpper(query), "COLLATE") {
		t.Fatalf("query = %q, want no COLLATE clause (migration 091 index uses default collation)", query)
	}
	wantPredicate := "WHERE scope_kind = '" + string(scope.KindStateSnapshot) + "' AND active_generation_id IS NOT NULL"
	if !strings.Contains(query, wantPredicate) {
		t.Fatalf("query = %q, want migration-091 partial index predicate %q", query, wantPredicate)
	}
	for _, wantClause := range []string{"AND scope_id > $1", "ORDER BY scope_id ASC", "LIMIT $2"} {
		if !strings.Contains(query, wantClause) {
			t.Fatalf("query = %q, want clause %q", query, wantClause)
		}
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit
// proves a caller-supplied zero/negative limit falls back to
// defaultCatchUpListLimit rather than sending an invalid or unbounded LIMIT.
func TestIngestionStoreListActiveStateSnapshotScopesDefaultsNonPositiveLimit(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 0); err != nil {
		t.Fatalf("ListActiveStateSnapshotScopes() error = %v, want nil", err)
	}
	if len(db.queries) != 1 {
		t.Fatalf("query count = %d, want 1", len(db.queries))
	}
	if got := db.queries[0].args; len(got) != 2 || got[0] != "" || got[1] != defaultCatchUpListLimit {
		t.Fatalf("query args = %#v, want [\"\", %d] (default limit)", got, defaultCatchUpListLimit)
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase proves the
// lister fails closed instead of panicking when constructed without a DB.
func TestIngestionStoreListActiveStateSnapshotScopesRequiresDatabase(t *testing.T) {
	t.Parallel()

	var store IngestionStore
	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("nil DB: error = nil, want non-nil")
	}
}

// TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError proves a scan
// failure is surfaced, not swallowed.
func TestIngestionStoreListActiveStateSnapshotScopesWrapsScanError(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{err: errors.New("scan boom")}},
	}
	store := NewIngestionStore(db)

	if _, err := store.ListActiveStateSnapshotScopes(context.Background(), "", 500); err == nil {
		t.Fatal("error = nil, want non-nil")
	}
}

func applyDriftCatchupLiveSchema(ctx context.Context, database *sql.DB) error {
	want := []string{
		"001_ingestion_scopes.sql",
		"091_ingestion_scopes_active_state_snapshot_index.sql",
	}
	byBase := make(map[string]migrations.Definition, len(want))
	for _, def := range migrations.BootstrapDefinitions() {
		byBase[path.Base(def.Path)] = def
	}
	for _, name := range want {
		def, ok := byBase[name]
		if !ok {
			return fmt.Errorf("required migration %s not found in BootstrapDefinitions()", name)
		}
		if _, err := database.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

// TestDriftCatchupListerKeysetPaginationAndIndexPlanLive proves against live
// PostgreSQL 18 that ListActiveStateSnapshotScopes pages cleanly past the
// 500-scope window using keyset pagination (`scope_id > $1`) and that
// EXPLAIN (ANALYZE, BUFFERS) uses migration 091's
// ingestion_scopes_active_state_snapshot_idx under both custom and generic
// plan modes for initial and continuation pages (#12322).
func TestDriftCatchupListerKeysetPaginationAndIndexPlanLive(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12322 drift catch-up keyset live proof")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "drift_catchup_12322", applyDriftCatchupLiveSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)

	const (
		decoyRepoCount     = 10000
		inactiveStateCount = 100
		activeStateCount   = 550
		defaultPageLimit   = 500
		smallPageLimit     = 200
		expectedIndexName  = "ingestion_scopes_active_state_snapshot_idx"
	)

	// Seed realistic decoy scopes (repository + inactive state_snapshot rows)
	// alongside >500 active state_snapshot scopes so the planner faces a
	// representative table and keyset pagination crosses the 500-scope window.
	for _, stmt := range []string{
		fmt.Sprintf(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT
    'git-repository-scope:' || lpad(i::text, 6, '0'),
    'repository', 'git', 'repo-' || i, 'git', 'p-' || i,
    NOW(), NOW(), 'active', 'gen-repo-' || i
FROM generate_series(1, %d) AS i`, decoyRepoCount),
		fmt.Sprintf(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT
    'state_snapshot:s3:inactive-' || lpad(i::text, 4, '0'),
    'state_snapshot', 's3', 'inactive-' || i, 'tfstate', 'p-inactive-' || i,
    NOW(), NOW(), 'active', NULL
FROM generate_series(1, %d) AS i`, inactiveStateCount),
		fmt.Sprintf(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT
    'state_snapshot:s3:active-' || lpad(i::text, 4, '0'),
    'state_snapshot', 's3', 'active-' || i, 'tfstate', 'p-active-' || i,
    NOW(), NOW(), 'active', 'gen-state-' || lpad(i::text, 4, '0')
FROM generate_series(1, %d) AS i`, activeStateCount),
		`ANALYZE ingestion_scopes`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed ingestion_scopes: %v", err)
		}
	}

	store := NewIngestionStore(SQLDB{DB: database})

	// 1. Prove default 500-scope page window + continuation reaches scopes 501..550.
	page1, err := store.ListActiveStateSnapshotScopes(ctx, "", defaultPageLimit)
	if err != nil {
		t.Fatalf("page 1 error = %v", err)
	}
	if len(page1) != defaultPageLimit {
		t.Fatalf("page 1 len = %d, want %d", len(page1), defaultPageLimit)
	}
	page2, err := store.ListActiveStateSnapshotScopes(ctx, page1[len(page1)-1].ScopeID, defaultPageLimit)
	if err != nil {
		t.Fatalf("page 2 error = %v", err)
	}
	if len(page2) != activeStateCount-defaultPageLimit {
		t.Fatalf("page 2 len = %d, want %d", len(page2), activeStateCount-defaultPageLimit)
	}

	// 2. Prove full keyset traversal across multiple pages with no gaps or duplicates.
	var collected []projector.PendingConfigStateDriftScope
	cursor := ""
	pageCount := 0
	for {
		page, err := store.ListActiveStateSnapshotScopes(ctx, cursor, smallPageLimit)
		if err != nil {
			t.Fatalf("keyset page %d (after %q) error = %v", pageCount+1, cursor, err)
		}
		pageCount++
		collected = append(collected, page...)
		if len(page) < smallPageLimit {
			break
		}
		cursor = page[len(page)-1].ScopeID
	}
	if pageCount != 3 {
		t.Fatalf("keyset traversal took %d pages for %d scopes at limit %d, want 3", pageCount, activeStateCount, smallPageLimit)
	}
	if len(collected) != activeStateCount {
		t.Fatalf("collected %d active state_snapshot scopes, want %d", len(collected), activeStateCount)
	}
	for i := 1; i <= activeStateCount; i++ {
		wantScope := fmt.Sprintf("state_snapshot:s3:active-%04d", i)
		wantGen := fmt.Sprintf("gen-state-%04d", i)
		if collected[i-1].ScopeID != wantScope || collected[i-1].GenerationID != wantGen {
			t.Fatalf("collected[%d] = %+v, want {ScopeID:%q GenerationID:%q}", i-1, collected[i-1], wantScope, wantGen)
		}
	}

	// 3. Prove EXPLAIN (ANALYZE, BUFFERS) uses migration 091's partial index
	// under both custom and generic plan modes for initial and continuation cursors.
	cursors := []struct {
		name  string
		after string
	}{
		{name: "initial", after: ""},
		{name: "continuation", after: page1[len(page1)-1].ScopeID},
	}
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, c := range cursors {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
				if err != nil {
					t.Fatalf("begin tx: %v", err)
				}
				defer func() { _ = tx.Rollback() }()
				if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = '"+mode+"'"); err != nil {
					t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
				}
				stmtName := fmt.Sprintf("drift_catchup_plan_%s_%s", mode, c.name)
				if _, err := tx.ExecContext(ctx, "PREPARE "+stmtName+"(text, int) AS "+listActiveStateSnapshotScopesLimitedQuery); err != nil {
					t.Fatalf("prepare %s: %v", stmtName, err)
				}
				rows, err := tx.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s('%s', %d)", stmtName, c.after, defaultPageLimit))
				if err != nil {
					t.Fatalf("explain execute: %v", err)
				}
				var plan strings.Builder
				for rows.Next() {
					var line string
					if err := rows.Scan(&line); err != nil {
						t.Fatalf("scan explain: %v", err)
					}
					plan.WriteString(line + "\n")
				}
				if err := rows.Err(); err != nil {
					t.Fatalf("explain rows: %v", err)
				}
				_ = rows.Close()
				if _, err := tx.ExecContext(ctx, "DEALLOCATE "+stmtName); err != nil {
					t.Fatalf("deallocate %s: %v", stmtName, err)
				}
				planText := plan.String()
				t.Logf("EXPLAIN (ANALYZE, BUFFERS) [%s/%s]:\n%s", mode, c.name, planText)
				if !strings.Contains(planText, expectedIndexName) {
					t.Fatalf("plan did not use %s:\n%s", expectedIndexName, planText)
				}
				if mode == "force_generic_plan" && !strings.Contains(planText, "scope_id > $1") {
					t.Fatalf("expected generic plan with $1 index cond:\n%s", planText)
				}
				if strings.Contains(planText, "Seq Scan") || strings.Contains(planText, "ingestion_scopes_pkey") {
					t.Fatalf("plan fell back to Seq Scan or pkey scan:\n%s", planText)
				}
			})
		}
	}
}
