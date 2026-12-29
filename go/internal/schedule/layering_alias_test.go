// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import (
	"testing"

	schedulecontract "github.com/eshu-hq/eshu/go/internal/contract/schedule"
)

func TestScheduleContractAlias(t *testing.T) {
	t.Parallel()

	if DefaultReconcileInterval != schedulecontract.DefaultReconcileInterval {
		t.Fatalf("DefaultReconcileInterval = %v, want %v", DefaultReconcileInterval, schedulecontract.DefaultReconcileInterval)
	}
	if NonVersionOwnedDependencyPrefix("git+https://example.com") != schedulecontract.NonVersionOwnedDependencyPrefix("git+https://example.com") {
		t.Fatal("NonVersionOwnedDependencyPrefix diverged from contract/schedule")
	}
}
