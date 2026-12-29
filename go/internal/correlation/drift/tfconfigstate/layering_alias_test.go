// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"testing"

	tfdrift "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
)

func TestTFConfigStateDriftParity(t *testing.T) {
	t.Parallel()

	addr := "module.net.aws_vpc.main[0]"
	got, gotOK := StripTrailingIndexSuffix(addr)
	want, wantOK := tfdrift.StripTrailingIndexSuffix(addr)
	if got != want || gotOK != wantOK {
		t.Fatalf("StripTrailingIndexSuffix(%q) = (%q, %t), want (%q, %t)", addr, got, gotOK, want, wantOK)
	}
}
