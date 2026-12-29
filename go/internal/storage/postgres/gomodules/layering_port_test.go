// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"testing"

	scannercontract "github.com/eshu-hq/eshu/go/internal/contract/scanner"
)

func TestGoModulesUsesLayer0ScannerContract(t *testing.T) {
	t.Parallel()

	if scannercontract.FenceReasonStaleEvidence != "stale_evidence" {
		t.Fatalf("unexpected fence reason %q", scannercontract.FenceReasonStaleEvidence)
	}
}
