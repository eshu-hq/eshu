// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

const skipRoute = "/api/v0/admin/skip"

func TestMountSkipRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountSkip(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountSkip(nil, ...) returned nil error")
	}
}

func TestMountSkipGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountSkip, skipRoute, `{"repository_id":"r"}`, nilStoreDetail)
}
