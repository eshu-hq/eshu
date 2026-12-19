// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/goldengate"
)

// This file is enrolled in the PR-triggered postgres-scheduled
// disposable_storage group (#11734), separate from delta_union_live_test.go,
// which carries the readiness-scheduled (cron/dispatch) row. The
// disposable_storage job sets ESHU_TEST_DELTA_UNION_POSTGRES_DSN with its
// DISPOSABLE opt-in instead of ESHU_POSTGRES_TEST_DSN, so bridge that pair
// onto the shared opener; local runs keep using ESHU_POSTGRES_TEST_DSN.
func openDeltaUnionOverCapLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()

	if dsn := strings.TrimSpace(os.Getenv("ESHU_TEST_DELTA_UNION_POSTGRES_DSN")); dsn != "" {
		if os.Getenv("ESHU_TEST_DELTA_UNION_POSTGRES_DISPOSABLE") != "1" {
			t.Fatal("ESHU_TEST_DELTA_UNION_POSTGRES_DSN is set without ESHU_TEST_DELTA_UNION_POSTGRES_DISPOSABLE=1")
		}
		t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	}
	return openDeltaUnionLiveDB(t)
}

// The #11734 in-SQL bound executes against real Postgres: with the cap
// shrunk below the seeded wanted set (6 base + 3 delta facts), the capped
// statement itself returns exactly cap+1 rows, and ReadDeltaUnionActive
// fails closed with the fact-rows cap error instead of a snapshot.
func TestFactStoreReadDeltaUnionActiveOverCapLive(t *testing.T) {
	ctx, db := openDeltaUnionOverCapLiveDB(t)
	seedDeltaUnionLiveScope(t, ctx, db)
	shrinkDeltaUnionFactCap(t, 5)

	rows, err := db.QueryContext(ctx, deltaUnionActiveFactsQuery,
		[]string{"scope-live-1", "scope-live-1"},
		[]string{"gen-live-delta", "gen-live-base"},
		maxDeltaUnionActiveFactRows+1)
	if err != nil {
		t.Fatalf("capped facts query error = %v, want nil", err)
	}
	returned := 0
	for rows.Next() {
		returned++
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		t.Fatalf("capped facts query rows error = %v, want nil", err)
	}
	_ = rows.Close()
	if got, want := returned, 6; got != want {
		t.Fatalf("capped facts query returned %d rows, want cap+1 (%d) of 9 seeded", got, want)
	}

	store := NewFactStore(SQLDB{DB: db})
	snapshot, err := store.ReadDeltaUnionActive(ctx, []string{"scope-live-1"})
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() error = %v, want *DeltaUnionCapError", err)
	}
	if overCap.Count != 6 || overCap.Limit != 5 || overCap.Unit != "fact rows" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=6 Limit=5 Unit=fact rows AtLeast=true", overCap)
	}
	if len(snapshot.Rows) != 0 || len(snapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on cap refusal", snapshot)
	}
}

func openDeltaUnionScopeCapLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("ESHU_TEST_DELTA_UNION_POSTGRES_DSN")) == "" &&
		strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN")) == "" {
		if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
			t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
		}
	}
	ctx, sqlDB := openDeltaUnionOverCapLiveDB(t)
	if _, err := sqlDB.ExecContext(ctx, `
		CREATE UNIQUE INDEX scope_generations_active_scope_idx
		    ON scope_generations (scope_id)
		    WHERE status = 'active'`); err != nil {
		t.Fatalf("create active scope unique index: %v", err)
	}
	return ctx, sqlDB
}

// TestFactStoreReadDeltaUnionActiveScopeCapLive proves #12300 on live
// PostgreSQL 18: 2000 active scopes (1999 full-active + tail delta-active
// scope-2000) succeeds without truncating scope-2000, and adding a 2001st
// active scope (scope-0000, which previously pushed scope-2000 off LIMIT 2000)
// fails closed with *apilibadmin.DeltaUnionCapError (Unit: "scopes",
// AtLeast: true).
func TestFactStoreReadDeltaUnionActiveScopeCapLive(t *testing.T) {
	ctx, sqlDB := openDeltaUnionScopeCapLiveDB(t)
	now := time.Now().UTC().Truncate(time.Second)

	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO ingestion_scopes (scope_id)
		SELECT 'scope-' || lpad(i::text, 4, '0')
		FROM generate_series(1, 2000) AS i`); err != nil {
		t.Fatalf("seed 2000 scopes: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at)
		SELECT 'gen-full-' || lpad(i::text, 4, '0'), 'scope-' || lpad(i::text, 4, '0'),
		       'sync', 'commit-full', false, $1, $1, 'active', $1
		FROM generate_series(1, 1999) AS i`, now); err != nil {
		t.Fatalf("seed 1999 full-active generations: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at, delta_baseline_commit_sha)
		VALUES
			('gen-2000-base', 'scope-2000', 'sync', 'commit-base', false, $1, $1, 'superseded', $1, NULL),
			('gen-2000-delta', 'scope-2000', 'sync', 'commit-delta', true, $2, $2, 'active', $2, 'commit-base')`,
		now.Add(-time.Hour), now); err != nil {
		t.Fatalf("seed tail delta-active scope-2000: %v", err)
	}
	for _, fact := range []struct {
		id, gen, kind, key, payload string
	}{
		{"f-base-keep", "gen-2000-base", "file", "file:repo-2000:keep.go", `{"repo_id":"repo-2000","relative_path":"keep.go"}`},
		{"f-base-old", "gen-2000-base", "file", "file:repo-2000:old.go", `{"repo_id":"repo-2000","relative_path":"old.go"}`},
		{"f-delta-repo", "gen-2000-delta", "repository", "repository:repo-2000", `{"repo_id":"repo-2000","delta_generation":true,"delta_relative_paths":["new.go"],"delta_deleted_relative_paths":["old.go"]}`},
		{"f-delta-new", "gen-2000-delta", "file", "file:repo-2000:new.go", `{"repo_id":"repo-2000","relative_path":"new.go"}`},
	} {
		if _, err := sqlDB.ExecContext(ctx, `
			INSERT INTO fact_records
				(fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
				 source_system, source_fact_key, observed_at, ingested_at, payload)
			VALUES ($1, 'scope-2000', $2, $3, $4, 'git', $4, $5, $5, $6::jsonb)`,
			fact.id, fact.gen, fact.kind, fact.key, now, fact.payload); err != nil {
			t.Fatalf("seed fact %s: %v", fact.id, err)
		}
	}

	store := NewFactStore(SQLDB{DB: sqlDB})
	snapshot, err := store.ReadDeltaUnionActive(ctx, nil)
	if err != nil {
		t.Fatalf("ReadDeltaUnionActive() at 2000 scopes error = %v, want nil", err)
	}
	expected := goldengate.AssembleDeltaUnionExpectations(snapshot.Rows, snapshot.Deltas)
	if len(expected) != 1 || expected[0].RepoID != "repo-2000" || !expected[0].ActiveIsDelta {
		t.Fatalf("expectations at 2000 scopes = %+v, want tail delta repo-2000 preserved", expected)
	}
	if _, ok := expected[0].Files["keep.go"]; !ok {
		t.Fatalf("expected files = %v, want keep.go from base", expected[0].Files)
	}
	if _, ok := expected[0].Files["new.go"]; !ok {
		t.Fatalf("expected files = %v, want new.go from delta", expected[0].Files)
	}
	if _, ok := expected[0].Files["old.go"]; ok {
		t.Fatalf("expected files = %v, want deleted old.go excluded", expected[0].Files)
	}

	// Insert a 2001st active scope sorting before scope-2000: previously
	// LIMIT 2000 silently truncated scope-2000 out of the unfiltered check.
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id) VALUES ('scope-0000')`); err != nil {
		t.Fatalf("seed scope-0000: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
		INSERT INTO scope_generations
			(generation_id, scope_id, trigger_kind, source_commit_sha, is_delta,
			 observed_at, ingested_at, status, activated_at)
		VALUES ('gen-full-0000', 'scope-0000', 'sync', 'commit-full', false, $1, $1, 'active', $1)`,
		now); err != nil {
		t.Fatalf("seed gen-full-0000: %v", err)
	}

	overSnapshot, err := store.ReadDeltaUnionActive(ctx, nil)
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("ReadDeltaUnionActive() at 2001 scopes error = %v, want *DeltaUnionCapError", err)
	}
	if overCap.Count != 2001 || overCap.Limit != 2000 || overCap.Unit != "scopes" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=2001 Limit=2000 Unit=scopes AtLeast=true", overCap)
	}
	if len(overSnapshot.Rows) != 0 || len(overSnapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on scope cap refusal", overSnapshot)
	}
}
