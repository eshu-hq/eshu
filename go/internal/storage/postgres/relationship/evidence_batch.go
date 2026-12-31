// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// UpsertEvidenceFacts persists evidence facts for a generation in bounded
// multi-row INSERT batches.
func (s *RelationshipStore) UpsertEvidenceFacts(
	ctx context.Context,
	generationID string,
	facts []relationships.EvidenceFact,
) error {
	return pgshared.UpsertEvidenceFacts(ctx, s.database, generationID, facts)
}

// UpsertEvidenceFactsCounted persists evidence facts for a generation and
// returns the number of newly inserted rows.
func (s *RelationshipStore) UpsertEvidenceFactsCounted(
	ctx context.Context,
	generationID string,
	facts []relationships.EvidenceFact,
) (int64, error) {
	return pgshared.UpsertEvidenceFactsCounted(ctx, s.database, generationID, facts)
}

// RetractTerraformRemoteStateEvidence deletes the TERRAFORM_REMOTE_STATE
// READS_CONFIG_FROM rows sourced at sourceRepoID under generationID whose
// evidence_id is not one of keep's.
func (s *RelationshipStore) RetractTerraformRemoteStateEvidence(
	ctx context.Context,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	return pgshared.RetractTerraformRemoteStateEvidence(ctx, s.database, generationID, sourceRepoID, keep)
}
