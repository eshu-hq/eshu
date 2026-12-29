// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"testing"

	awscarry "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
)

func TestFactsCarryUsesLayer0AWSCarryContract(t *testing.T) {
	t.Parallel()

	if len(awscarry.NonCarriedServices()) == 0 {
		t.Fatal("expected non-empty NonCarriedServices")
	}
	var _ awscarry.Store = (*Store)(nil)
}
