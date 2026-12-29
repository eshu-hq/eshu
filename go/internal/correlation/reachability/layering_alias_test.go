// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"testing"

	scannercontract "github.com/eshu-hq/eshu/go/internal/contract/scanner"
)

func TestReachabilityScannerContractAlias(t *testing.T) {
	t.Parallel()

	if DefaultScanInterval != scannercontract.DefaultScanInterval {
		t.Fatalf("DefaultScanInterval = %v, want %v", DefaultScanInterval, scannercontract.DefaultScanInterval)
	}
}
