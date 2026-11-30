// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

const backfillRoute = "/api/v0/admin/backfill"

func TestMountBackfillRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountBackfill(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountBackfill(nil, ...) returned nil error")
	}
}

func TestMountBackfillGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountBackfill, backfillRoute, `{"scope_id":"s"}`, nilStoreDetail)
}
