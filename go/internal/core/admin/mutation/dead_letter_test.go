// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

const deadLetterRoute = "/api/v0/admin/dead-letter"

func TestMountDeadLetterRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountDeadLetter(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountDeadLetter(nil, ...) returned nil error")
	}
}

func TestMountDeadLetterGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountDeadLetter, deadLetterRoute, `{"scope_id":"s"}`, nilStoreDetail)
}
