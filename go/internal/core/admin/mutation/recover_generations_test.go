// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

const recoverGenerationsRoute = "/api/v0/admin/recover-generations"

func TestMountRecoverGenerationsRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountRecoverGenerations(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountRecoverGenerations(nil, ...) returned nil error")
	}
}

// TestMountRecoverGenerationsGuardAndNilStore: core checks the recovery
// port before the admin store, so a nil DB answers the recovery 503.
func TestMountRecoverGenerationsGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountRecoverGenerations, recoverGenerationsRoute,
		`{"scope_ids":["s"],"reason":"r","idempotency_key":"k"}`, nilRecoveryDetail)
}
