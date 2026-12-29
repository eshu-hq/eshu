// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"testing"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

func TestBackfillUsesLayer0RelationshipContract(t *testing.T) {
	t.Parallel()

	deduped := relcontract.DedupeEvidenceFacts([]relcontract.EvidenceFact{
		{EvidenceKind: "k", RelationshipType: "DEPENDS_ON", SourceRepoID: "r1", TargetRepoID: "r2"},
		{EvidenceKind: "k", RelationshipType: "DEPENDS_ON", SourceRepoID: "r1", TargetRepoID: "r2"},
	})
	if len(deduped) != 1 {
		t.Fatalf("DedupeEvidenceFacts() len = %d, want 1", len(deduped))
	}
}
