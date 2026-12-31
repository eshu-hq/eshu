// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"crypto/sha1" // #nosec G505 -- non-cryptographic content-addressing digest for stable schema ID generation
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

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

// EvidenceInsertColumns is the number of columns bound per evidence row in the
// relationship_evidence_facts insert. It pairs with EvidenceInsertBatchRows to
// size the multi-row INSERT placeholder list.
const EvidenceInsertColumns = 12

// EvidenceInsertBatchRows bounds how many evidence rows one multi-row INSERT
// statement carries. Each backfill evidence row is small and the insert is
// `ON CONFLICT (evidence_id) DO NOTHING`, so batching trades a few large
// statements for the per-row round-trips that dominated the deferred backfill
// long pole (issue #3704): one ExecContext per fact became one ExecContext per
// 500 facts. 500 matches the fact-write batch size (FactStore upserts 500 rows)
// and stays well under PostgreSQL's 65535 bound-parameter limit
// (500 * 12 = 6000 parameters).
const EvidenceInsertBatchRows = 500

// InsertEvidenceFactBatchPrefix and InsertEvidenceFactBatchSuffix wrap the
// dynamically generated per-row placeholder tuples of a multi-row evidence
// INSERT into relationship_evidence_facts (issue #3704). The column order is
// (evidence_id, generation_id, evidence_kind, relationship_type, source_repo_id,
// target_repo_id, source_entity_id, target_entity_id, confidence, rationale,
// details, observed_at), and the suffix keeps `ON CONFLICT (evidence_id) DO
// NOTHING` so a batched insert is idempotent and writes the identical rows the
// prior per-row path did.
const InsertEvidenceFactBatchPrefix = `
INSERT INTO relationship_evidence_facts (
    evidence_id, generation_id, evidence_kind, relationship_type,
    source_repo_id, target_repo_id, source_entity_id, target_entity_id,
    confidence, rationale, details, observed_at
) VALUES `

// InsertEvidenceFactBatchSuffix wraps the multi-row evidence INSERT suffix.
const InsertEvidenceFactBatchSuffix = `
ON CONFLICT (evidence_id) DO NOTHING
`

// RetractTerraformRemoteStateEvidenceSQL deletes one reader generation's
// terraform_remote_state evidence rows outside the keep set (#12724). The
// (generation_id, relationship_type) equality prefix rides
// relationship_evidence_generation_idx; evidence_kind and source_repo_id
// narrow to the reader's own remote-state rows, so unrelated evidence under
// the same generation is never touched. Kind and type are bound from the Go
// constants, never spelled in SQL.
const RetractTerraformRemoteStateEvidenceSQL = `
DELETE FROM relationship_evidence_facts
WHERE generation_id = $1
  AND relationship_type = $2
  AND evidence_kind = $3
  AND source_repo_id = $4
  AND evidence_id <> ALL($5::text[])
`

// EvidenceFactID returns the content-addressed evidence_id of f under
// generationID and its marshaled details. It is the one definition of the id:
// the insert writes it and RetractTerraformRemoteStateEvidence matches its
// keep set against it, so a kept fact can never be deleted (#12724).
func EvidenceFactID(generationID string, f relationships.EvidenceFact) (string, []byte, error) {
	detailsJSON, err := json.Marshal(f.Details)
	if err != nil {
		return "", nil, fmt.Errorf("marshal evidence details: %w", err)
	}
	return RelationshipDigest(
		"evidence",
		generationID,
		string(f.EvidenceKind),
		string(f.RelationshipType),
		f.SourceRepoID,
		f.TargetRepoID,
		f.SourceEntityID,
		f.TargetEntityID,
		fmt.Sprintf("%.12g", f.Confidence),
		f.Rationale,
		string(detailsJSON),
	), detailsJSON, nil
}

// EvidenceRowPlaceholders returns the `($base+1, ..., $base+12)` placeholder
// tuple for one evidence row in a multi-row INSERT.
func EvidenceRowPlaceholders(base int) string {
	var sb strings.Builder
	sb.WriteByte('(')
	for c := 0; c < EvidenceInsertColumns; c++ {
		if c > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('$')
		sb.WriteString(strconv.Itoa(base + c + 1))
	}
	sb.WriteByte(')')
	return sb.String()
}

func insertEvidenceFactBatch(
	ctx context.Context,
	database db.ExecQueryer,
	generationID string,
	facts []relationships.EvidenceFact,
	now time.Time,
) (int64, error) {
	if len(facts) == 0 {
		return 0, nil
	}
	var sb strings.Builder
	sb.WriteString(InsertEvidenceFactBatchPrefix)
	args := make([]any, 0, len(facts)*EvidenceInsertColumns)
	for i, f := range facts {
		evidenceID, detailsJSON, err := EvidenceFactID(generationID, f)
		if err != nil {
			return 0, err
		}
		if i > 0 {
			sb.WriteString(", ")
		}
		base := i * EvidenceInsertColumns
		sb.WriteString(EvidenceRowPlaceholders(base))
		args = append(
			args,
			evidenceID,
			generationID,
			string(f.EvidenceKind),
			string(f.RelationshipType),
			payloadstore.EmptyToNil(f.SourceRepoID),
			payloadstore.EmptyToNil(f.TargetRepoID),
			payloadstore.EmptyToNil(f.SourceEntityID),
			payloadstore.EmptyToNil(f.TargetEntityID),
			f.Confidence,
			f.Rationale,
			detailsJSON,
			now,
		)
	}
	sb.WriteString(InsertEvidenceFactBatchSuffix)

	result, err := database.ExecContext(ctx, sb.String(), args...)
	if err != nil {
		return 0, fmt.Errorf("insert evidence fact batch (%d rows): %w", len(facts), err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("insert evidence fact batch (%d rows) rows affected: %w", len(facts), err)
	}
	return inserted, nil
}

// UpsertEvidenceFacts persists evidence facts for a generation in bounded
// multi-row INSERT batches.
func UpsertEvidenceFacts(
	ctx context.Context,
	database db.ExecQueryer,
	generationID string,
	facts []relationships.EvidenceFact,
) error {
	_, err := UpsertEvidenceFactsCounted(ctx, database, generationID, facts)
	return err
}

// UpsertEvidenceFactsCounted persists evidence facts for a generation and
// returns the number of newly inserted rows.
func UpsertEvidenceFactsCounted(
	ctx context.Context,
	database db.ExecQueryer,
	generationID string,
	facts []relationships.EvidenceFact,
) (int64, error) {
	if len(facts) == 0 {
		return 0, nil
	}
	facts = relationships.DedupeEvidenceFacts(facts)
	if len(facts) == 0 {
		return 0, nil
	}

	var inserted int64
	now := time.Now().UTC()
	for start := 0; start < len(facts); start += EvidenceInsertBatchRows {
		end := start + EvidenceInsertBatchRows
		if end > len(facts) {
			end = len(facts)
		}
		n, err := insertEvidenceFactBatch(ctx, database, generationID, facts[start:end], now)
		if err != nil {
			return 0, err
		}
		inserted += n
	}
	return inserted, nil
}

// RetractTerraformRemoteStateEvidence deletes TERRAFORM_REMOTE_STATE
// READS_CONFIG_FROM rows outside keep.
func RetractTerraformRemoteStateEvidence(
	ctx context.Context,
	database db.ExecQueryer,
	generationID, sourceRepoID string,
	keep []relationships.EvidenceFact,
) (int64, error) {
	if strings.TrimSpace(generationID) == "" || strings.TrimSpace(sourceRepoID) == "" {
		return 0, fmt.Errorf("retract terraform_remote_state evidence: generation and source repository are required")
	}
	keepIDs := make([]string, 0, len(keep))
	for _, fact := range keep {
		id, _, err := EvidenceFactID(generationID, fact)
		if err != nil {
			return 0, err
		}
		keepIDs = append(keepIDs, id)
	}
	result, err := database.ExecContext(ctx, RetractTerraformRemoteStateEvidenceSQL,
		generationID,
		string(relationships.RelReadsConfigFrom),
		string(relationships.EvidenceKindTerraformRemoteState),
		sourceRepoID,
		keepIDs,
	)
	if err != nil {
		return 0, fmt.Errorf("retract terraform_remote_state evidence for generation %q: %w", generationID, err)
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("retract terraform_remote_state evidence rows affected: %w", err)
	}
	return deleted, nil
}

// EvidenceStore adapts a db.ExecQueryer to backfill.EvidenceStore without
// importing root postgres.
type EvidenceStore struct {
	database db.ExecQueryer
}

// NewEvidenceStore constructs a leaf EvidenceStore over database.
func NewEvidenceStore(database db.ExecQueryer) EvidenceStore {
	return EvidenceStore{database: database}
}

// UpsertEvidenceFacts persists evidence facts for generationID.
func (s EvidenceStore) UpsertEvidenceFacts(ctx context.Context, generationID string, facts []relationships.EvidenceFact) error {
	return UpsertEvidenceFacts(ctx, s.database, generationID, facts)
}

// UpsertEvidenceFactsCounted persists evidence facts and returns inserted row count.
func (s EvidenceStore) UpsertEvidenceFactsCounted(ctx context.Context, generationID string, facts []relationships.EvidenceFact) (int64, error) {
	return UpsertEvidenceFactsCounted(ctx, s.database, generationID, facts)
}

// RetractTerraformRemoteStateEvidence deletes remote-state evidence outside keep.
func (s EvidenceStore) RetractTerraformRemoteStateEvidence(ctx context.Context, generationID, sourceRepoID string, keep []relationships.EvidenceFact) (int64, error) {
	return RetractTerraformRemoteStateEvidence(ctx, s.database, generationID, sourceRepoID, keep)
}

// RelationshipSchemaSQL is the canonical DDL for relationship tables shared
// across root postgres and leaf test harnesses.
const RelationshipSchemaSQL = `
CREATE TABLE IF NOT EXISTS relationship_assertions (
    assertion_id TEXT PRIMARY KEY,
    source_repo_id TEXT NOT NULL,
    target_repo_id TEXT NOT NULL,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    decision TEXT NOT NULL,
    reason TEXT NOT NULL,
    actor TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_assertions_lookup_idx
    ON relationship_assertions (relationship_type, source_repo_id, target_repo_id);

CREATE TABLE IF NOT EXISTS relationship_generations (
    generation_id TEXT PRIMARY KEY,
    scope TEXT NOT NULL,
    run_id TEXT,
    status TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS relationship_generations_scope_idx
    ON relationship_generations (scope, status, created_at DESC);

CREATE TABLE IF NOT EXISTS relationship_evidence_facts (
    evidence_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    evidence_kind TEXT NOT NULL,
    relationship_type TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    confidence DOUBLE PRECISION NOT NULL,
    rationale TEXT NOT NULL,
    details JSONB NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_evidence_generation_idx
    ON relationship_evidence_facts (generation_id, relationship_type);

CREATE TABLE IF NOT EXISTS relationship_candidates (
    candidate_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    confidence DOUBLE PRECISION NOT NULL,
    evidence_count INTEGER NOT NULL,
    rationale TEXT NOT NULL,
    details JSONB NOT NULL
);

CREATE INDEX IF NOT EXISTS relationship_candidates_generation_idx
    ON relationship_candidates (generation_id, relationship_type);

CREATE TABLE IF NOT EXISTS resolved_relationships (
    resolved_id TEXT PRIMARY KEY,
    generation_id TEXT NOT NULL,
    source_repo_id TEXT,
    target_repo_id TEXT,
    source_entity_id TEXT,
    target_entity_id TEXT,
    relationship_type TEXT NOT NULL,
    confidence DOUBLE PRECISION NOT NULL,
    evidence_count INTEGER NOT NULL,
    rationale TEXT NOT NULL,
    resolution_source TEXT NOT NULL,
    details JSONB NOT NULL
);

CREATE INDEX IF NOT EXISTS resolved_relationships_generation_idx
    ON resolved_relationships (generation_id, relationship_type);

CREATE INDEX IF NOT EXISTS resolved_relationships_source_repo_idx
    ON resolved_relationships (source_repo_id, generation_id, relationship_type)
    WHERE source_repo_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS resolved_relationships_target_repo_idx
    ON resolved_relationships (target_repo_id, generation_id, relationship_type)
    WHERE target_repo_id IS NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS resolved_relationships_identity_idx
    ON resolved_relationships (
        generation_id,
        COALESCE(source_entity_id, source_repo_id),
        COALESCE(target_entity_id, target_repo_id),
        relationship_type
    );
`
