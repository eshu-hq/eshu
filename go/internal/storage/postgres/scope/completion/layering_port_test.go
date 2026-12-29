// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package completionstore

import (
	"testing"

	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
)

func TestScopeCompletionUsesLayer0CrossScopeContract(t *testing.T) {
	t.Parallel()

	if crossscopecontract.ReadinessWaitMaxKeys <= 0 {
		t.Fatalf("unexpected ReadinessWaitMaxKeys %d", crossscopecontract.ReadinessWaitMaxKeys)
	}
}
