// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"testing"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
)

func TestLayer0CypherContractWiring(t *testing.T) {
	if contractwrite.DefaultBatchSize <= 0 {
		t.Fatalf("DefaultBatchSize must be positive")
	}
	if contractwrite.OperationUpsertNode == "" {
		t.Fatalf("OperationUpsertNode must not be empty")
	}
}
