// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannerimage

import (
	"testing"

	schedulecontract "github.com/eshu-hq/eshu/go/internal/contract/schedule"
)

func TestScannerImageUsesLayer0ScheduleContract(t *testing.T) {
	t.Parallel()

	if schedulecontract.DefaultReconcileInterval <= 0 {
		t.Fatalf("unexpected DefaultReconcileInterval %v", schedulecontract.DefaultReconcileInterval)
	}
}
