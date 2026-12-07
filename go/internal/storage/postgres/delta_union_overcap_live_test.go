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

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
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
	if overCap.Count != 6 || overCap.Limit != 5 || overCap.Unit != "fact rows" {
		t.Fatalf("cap error = %+v, want Count=6 Limit=5 Unit=fact rows", overCap)
	}
	if len(snapshot.Rows) != 0 || len(snapshot.Deltas) != 0 {
		t.Fatalf("snapshot = %+v, want discarded on cap refusal", snapshot)
	}
}
