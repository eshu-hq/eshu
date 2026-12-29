// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"testing"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

func TestTargetedBackfillUsesLayer0RelationshipContract(t *testing.T) {
	t.Parallel()

	var fact relcontract.EvidenceFact
	if fact.RelationshipType != "" {
		t.Fatalf("unexpected zero-value fact %+v", fact)
	}
}
