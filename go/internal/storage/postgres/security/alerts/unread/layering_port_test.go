// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package unread

import (
	"context"
	"testing"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
)

func TestSecurityAlertsUnreadUsesLayer0CollectorContract(t *testing.T) {
	t.Parallel()

	var writer collectorcontract.GenerationStateWriter = func(context.Context, collectorcontract.CommitExecutor) error {
		return nil
	}
	if writer == nil {
		t.Fatal("expected non-nil GenerationStateWriter")
	}
}
