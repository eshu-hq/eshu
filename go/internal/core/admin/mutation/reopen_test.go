// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

const reopenRoute = "/api/v0/admin/reopen"

func TestMountReopenRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountReopen(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountReopen(nil, ...) returned nil error")
	}
}

func TestMountReopenGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountReopen, reopenRoute,
		`{"domain":"workload_materialization","scope_id":"s","reason":"r","idempotency_key":"k"}`, nilStoreDetail)
}

// TestReopenScopeRowLockColumnIsIngestedAt pins the one ingestion_scopes
// UPDATE column. The rollover fence is SELECT ... FOR UPDATE, which needs
// UPDATE on some column; the manifest names ingested_at and nothing else,
// so the role can never move active_generation_id.
func TestReopenScopeRowLockColumnIsIngestedAt(t *testing.T) {
	t.Parallel()
	var rows [][]string
	for _, g := range operationGrants(t, mutation.Reopen) {
		if g.Table == "ingestion_scopes" && g.Privilege == mutation.PrivilegeUpdate {
			rows = append(rows, g.Columns)
		}
	}
	if len(rows) != 1 || !slices.Equal(rows[0], []string{"ingested_at"}) {
		t.Fatalf("reopen ingestion_scopes UPDATE rows = %v, want exactly [[ingested_at]]", rows)
	}
}

// TestReopenFactWorkItemsUpdateGrantsReplayAttemptBaseline pins the #11184
// lockstep between ReopenSucceededReducerSetClause and the least-privilege
// reopen manifest: reopening a succeeded reducer row resets
// replay_attempt_baseline alongside attempt_count, so the manifest must grant
// UPDATE on replay_attempt_baseline.
func TestReopenFactWorkItemsUpdateGrantsReplayAttemptBaseline(t *testing.T) {
	t.Parallel()
	for _, g := range operationGrants(t, mutation.Reopen) {
		if g.Table == "fact_work_items" && g.Privilege == mutation.PrivilegeUpdate {
			if !slices.Contains(g.Columns, "replay_attempt_baseline") {
				t.Fatalf("reopen fact_work_items UPDATE columns = %v, missing replay_attempt_baseline", g.Columns)
			}
			return
		}
	}
	t.Fatal("reopen manifest missing fact_work_items UPDATE grant")
}
