// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import (
	"encoding/json"
	"testing"
	"time"
)

func TestScheduleContractSurface(t *testing.T) {
	if DefaultReconcileInterval != 30*time.Second {
		t.Fatalf("DefaultReconcileInterval = %v, want 30s", DefaultReconcileInterval)
	}
	if DerivedTargetSkipReasonAdmissionUnauthorized == "" || DerivedTargetSkipReasonConflictingDuplicate == "" {
		t.Fatal("derived target skip reasons must be non-empty")
	}
	d, set, err := ParseScanIntervalValue(json.RawMessage(`"5m"`))
	if err != nil || !set || d != 5*time.Minute {
		t.Fatalf("ParseScanIntervalValue = (%v, %v, %v)", d, set, err)
	}
	if v, ok := ExactOwnedDependencyVersionForEcosystem("go", "v1.2.3"); !ok || v != "v1.2.3" {
		t.Fatalf("ExactOwnedDependencyVersionForEcosystem(go, v1.2.3) = (%q, %v)", v, ok)
	}
	if _, ok := ExactOwnedDependencyVersionForEcosystem("go", "latest"); ok {
		t.Fatal("latest must not be accepted as exact version")
	}
}
