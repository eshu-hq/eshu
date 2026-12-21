// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11159 disposable PostgreSQL 18 proof, on the production bootstrap schema, that an admin force-replay of a flagged unsafe dead_letter consumes cross_scope_replay_required (the replayed run IS the owed rerun) through the least-privilege replay UPDATE; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
)

// TestAdminReplayConsumesCrossScopeFlagLive proves the admin replay consumes
// a #11159 preserved flag: the force-replayed run IS the owed rerun, so the
// row returns to pending with cross_scope_replay_required FALSE. It replays
// through the least-privilege replay role, so it also proves the
// cross_scope_replay_required UPDATE grant sufficient.
func TestAdminReplayConsumesCrossScopeFlagLive(t *testing.T) {
	db := openLiveDatabase(t)
	s := db.seedWork(t, "fc")
	// The unsafe seed row dead-lettered with its replay debt preserved, the
	// #11159 unsafe-fail outcome.
	db.exec(`UPDATE fact_work_items SET cross_scope_replay_required = TRUE WHERE work_item_id = $1`, s.unsafe)

	store := query.NewPostgresAdminStore(db.admin, nil)
	items, err := store.ReplayFailedWorkItems(db.ctx, admin.ReplayWorkItemFilter{WorkItemIDs: []string{s.unsafe}})
	if err != nil {
		t.Fatalf("ReplayFailedWorkItems() error = %v", err)
	}
	if len(items) != 1 || items[0].Status != "pending" {
		t.Fatalf("ReplayFailedWorkItems() = %+v, want one pending row", items)
	}
	var flag bool
	if err := db.admin.QueryRowContext(db.ctx,
		`SELECT cross_scope_replay_required FROM fact_work_items WHERE work_item_id = $1`, s.unsafe).Scan(&flag); err != nil {
		t.Fatalf("read replayed flag: %v", err)
	}
	if flag {
		t.Fatal("cross_scope_replay_required = true after force-replay, want consumed")
	}
}
