// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scanner

import (
	"testing"
	"time"
)

func TestStaleEvidenceDefaultInterval(t *testing.T) {
	t.Parallel()

	if DefaultScanInterval != 24*time.Hour {
		t.Fatalf("DefaultScanInterval = %v, want 24h", DefaultScanInterval)
	}
	if FenceReasonStaleEvidence != "stale_evidence" {
		t.Fatalf("FenceReasonStaleEvidence = %q, want stale_evidence", FenceReasonStaleEvidence)
	}
}
