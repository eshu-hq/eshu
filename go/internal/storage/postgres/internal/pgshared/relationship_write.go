// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"crypto/sha1" // #nosec G505 -- non-cryptographic content-addressing digest for stable schema ID generation
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	crossrepo "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// InsertCandidateSQL inserts one relationship candidate row idempotently.
const InsertCandidateSQL = `
INSERT INTO relationship_candidates (
    candidate_id, generation_id, source_repo_id, target_repo_id,
    source_entity_id, target_entity_id, relationship_type,
    confidence, evidence_count, rationale, details
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (candidate_id) DO NOTHING
`

// InsertResolvedSQL never updates a stored row (ON CONFLICT DO NOTHING) and
// no other statement UPDATEs resolved_relationships. Active rows remain
// immutable and leave only through the sanctioned same-generation replace
// prune or the single registered Rule A retention deleter.
const InsertResolvedSQL = `
INSERT INTO resolved_relationships (
    resolved_id, generation_id, source_repo_id, target_repo_id,
    source_entity_id, target_entity_id, relationship_type,
    confidence, evidence_count, rationale, resolution_source, details
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
ON CONFLICT (
    generation_id,
    COALESCE(source_entity_id, source_repo_id),
    COALESCE(target_entity_id, target_repo_id),
    relationship_type
) DO NOTHING
`

// RelationshipDigest builds a stable short identifier from one or more parts.
func RelationshipDigest(prefix string, parts ...string) string {
	normalized := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			normalized[i] = "<none>"
		} else {
			normalized[i] = part
		}
	}
	h := sha1.New() // #nosec G401 -- non-cryptographic stable schema ID digest, not a security primitive
	h.Write([]byte(strings.Join(normalized, "\n")))
	digest := hex.EncodeToString(h.Sum(nil))[:16]
	return fmt.Sprintf("%s_%s", prefix, digest)
}

// RelationshipCandidateID returns the candidate_id UpsertRelationshipCandidates
// writes for the i-th candidate of a generation. Both RelationshipStore and
// the same-generation replace compute candidate IDs with it so they never
// disagree.
func RelationshipCandidateID(generationID string, i int, c relationships.Candidate) string {
	return RelationshipDigest(
		"candidate", generationID,
		c.SourceEntityID, c.TargetEntityID,
		string(c.RelationshipType), fmt.Sprintf("%d", i),
	)
}

// UpsertRelationshipCandidates persists relationship candidates for a
// generation using the provided executor.
func UpsertRelationshipCandidates(
	ctx context.Context,
	database db.Executor,
	generationID string,
	candidates []relationships.Candidate,
) error {
	if len(candidates) == 0 {
		return nil
	}

	for i, c := range candidates {
		candidateID := RelationshipCandidateID(generationID, i, c)
		detailsJSON, err := json.Marshal(c.Details)
		if err != nil {
			return fmt.Errorf("marshal candidate details: %w", err)
		}
		if _, err := database.ExecContext(
			ctx, InsertCandidateSQL,
			candidateID,
			generationID,
			payloadstore.EmptyToNil(c.SourceRepoID),
			payloadstore.EmptyToNil(c.TargetRepoID),
			payloadstore.EmptyToNil(c.SourceEntityID),
			payloadstore.EmptyToNil(c.TargetEntityID),
			string(c.RelationshipType),
			c.Confidence,
			c.EvidenceCount,
			c.Rationale,
			detailsJSON,
		); err != nil {
			return fmt.Errorf("insert candidate: %w", err)
		}
	}
	return nil
}

// UpsertResolvedRelationships persists resolved relationships for a generation
// using the provided executor and returns the count of newly inserted rows
// plus the distinct non-empty source and target repository IDs.
func UpsertResolvedRelationships(
	ctx context.Context,
	database db.Executor,
	generationID string,
	resolved []relationships.ResolvedRelationship,
) (crossrepo.ResolvedUpsertResult, error) {
	if len(resolved) == 0 {
		return crossrepo.ResolvedUpsertResult{}, nil
	}

	var result crossrepo.ResolvedUpsertResult
	seen := make(map[string]struct{}, len(resolved))
	for _, r := range resolved {
		resolvedID := relationships.ResolvedRelationshipID(generationID, r)
		detailsJSON, err := json.Marshal(r.Details)
		if err != nil {
			return crossrepo.ResolvedUpsertResult{}, fmt.Errorf("marshal resolved details: %w", err)
		}
		execResult, err := database.ExecContext(
			ctx, InsertResolvedSQL,
			resolvedID,
			generationID,
			payloadstore.EmptyToNil(r.SourceRepoID),
			payloadstore.EmptyToNil(r.TargetRepoID),
			payloadstore.EmptyToNil(r.SourceEntityID),
			payloadstore.EmptyToNil(r.TargetEntityID),
			string(r.RelationshipType),
			r.Confidence,
			r.EvidenceCount,
			r.Rationale,
			string(r.ResolutionSource),
			detailsJSON,
		)
		if err != nil {
			return crossrepo.ResolvedUpsertResult{}, fmt.Errorf("insert resolved: %w", err)
		}
		affected, err := execResult.RowsAffected()
		if err != nil {
			return crossrepo.ResolvedUpsertResult{}, fmt.Errorf("insert resolved: rows affected: %w", err)
		}
		result.Inserted += affected
		for _, repoID := range []string{r.SourceRepoID, r.TargetRepoID} {
			repoID = strings.TrimSpace(repoID)
			if repoID == "" {
				continue
			}
			if _, ok := seen[repoID]; ok {
				continue
			}
			seen[repoID] = struct{}{}
			result.RepoIDs = append(result.RepoIDs, repoID)
		}
	}
	return result, nil
}
