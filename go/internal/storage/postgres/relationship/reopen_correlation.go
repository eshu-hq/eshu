// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"fmt"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// listResolvedByReposWithCorpusFenceAndFingerprintSQL is
// listResolvedByReposWithCorpusFenceSQL with the #8283 input fingerprint: the
// by-repos rows move into a MATERIALIZED input_rows CTE, which also carries
// resolved_id, and the fingerprint is ResolvedInputDigestSQL over those same
// rows, so the verdict, the rows, and the fingerprint of exactly those rows
// come from one statement snapshot and the rows are read once. It is derived
// from the shipped fused read by markers, never copied: the fence CTE, the
// by-repos predicate, the select list, and the order are its text. Measured on
// the #6740 seed it costs about 0.2 ms over the shipped read with the same
// buffers (#8283).
var listResolvedByReposWithCorpusFenceAndFingerprintSQL = deriveFingerprintedFusedRead(
	listResolvedByReposWithCorpusFenceSQL,
)

// deriveFingerprintedFusedRead builds the fingerprinted fused read from the
// shipped one. It panics when a marker is missing or repeated, so a rewrite of
// the fused read fails at package initialization instead of silently
// fingerprinting other rows than it returns.
func deriveFingerprintedFusedRead(fused string) string {
	const (
		selectMarker = "\n)\nSELECT fence.complete,"
		joinMarker   = "FROM fence\nLEFT JOIN (\n"
		closeMarker  = "\n) AS r ON fence.complete\n"
		innerSelect  = "  SELECT r.source_repo_id,"
	)
	for _, marker := range []string{selectMarker, joinMarker, closeMarker, innerSelect} {
		if count := strings.Count(fused, marker); count != 1 {
			panic(fmt.Sprintf("derive fingerprinted fused read: marker %q occurs %d times, want 1", marker, count))
		}
	}
	selectAt := strings.Index(fused, selectMarker)
	joinAt := strings.Index(fused, joinMarker)
	closeAt := strings.Index(fused, closeMarker)
	fenceCTE := fused[:selectAt+len("\n)")]
	selectList := fused[selectAt+len("\n)\nSELECT fence.complete,") : joinAt]
	inner := strings.Replace(fused[joinAt+len(joinMarker):closeAt], innerSelect, "  SELECT r.resolved_id, r.source_repo_id,", 1)
	orderBy := fused[closeAt+len(closeMarker):]
	return fenceCTE + `,
input_rows AS MATERIALIZED (
` + inner + `
),
input_fingerprint AS MATERIALIZED (
  SELECT ` + backfill.ResolvedInputDigestSQL("input_rows.resolved_id") + ` AS value
  FROM input_rows
)
SELECT fence.complete, input_fingerprint.value,` + selectList + `FROM fence
CROSS JOIN input_fingerprint
LEFT JOIN input_rows AS r ON fence.complete
` + orderBy
}

// GetFingerprintedResolvedRelationshipsForReposWithCorpusFence is
// GetResolvedRelationshipsForReposWithCorpusFence plus the input fingerprint
// of the rows it returned, computed in the same statement (#8283). The
// deployable_unit_correlation handler records the fingerprint on success and
// the deferred-maintenance reopen compares against it. An empty repository
// set reads no row and fingerprints as reducercontract.EmptyResolvedReadFingerprint.
func (s *RelationshipStore) GetFingerprintedResolvedRelationshipsForReposWithCorpusFence(
	ctx context.Context,
	repoIDs []string,
) ([]relationships.ResolvedRelationship, bool, reducercontract.ResolvedReadFingerprint, error) {
	repoIDs = uniqueNonEmptyStrings(repoIDs)
	fingerprint := reducercontract.ResolvedReadFingerprint{RepoIDs: repoIDs}
	if len(repoIDs) == 0 {
		complete, err := s.AreActiveScopeRelationshipGenerationsComplete(ctx)
		if err != nil {
			return nil, false, fingerprint, err
		}
		fingerprint.Value = reducercontract.EmptyResolvedReadFingerprint
		return nil, complete, fingerprint, nil
	}

	placeholderList, args := repoIDPlaceholders(repoIDs)
	sqlRows, err := s.database.QueryContext(ctx,
		fmt.Sprintf(listResolvedByReposWithCorpusFenceAndFingerprintSQL, placeholderList, placeholderList), args...)
	if err != nil {
		return nil, false, fingerprint, fmt.Errorf("list fingerprinted resolved by repos with corpus fence: %w", err)
	}
	defer func() { _ = sqlRows.Close() }()

	resolved, complete, err := scanCorpusFencedResolvedRowsInto(sqlRows, &fingerprint.Value)
	return resolved, complete, fingerprint, err
}

// RecordDeployableUnitReopenFingerprint stores the read-time fingerprint of a
// deployable_unit_correlation run that is about to succeed (#8283), fenced on
// the exact claim (workItemID plus claimedAt, the claim's last_attempt_at, and
// a live claim_until). It never recomputes the fingerprint: the value is the
// one the fenced read returned. It returns an error wrapping
// reducercontract.ErrExecutionClaimRejected when the claim no longer holds the
// item or a later claim already recorded a row.
func (s *RelationshipStore) RecordDeployableUnitReopenFingerprint(
	ctx context.Context,
	workItemID string,
	claimedAt time.Time,
	fingerprint reducercontract.ResolvedReadFingerprint,
) error {
	repoIDs := fingerprint.RepoIDs
	if repoIDs == nil {
		repoIDs = []string{}
	}
	result, err := s.database.ExecContext(ctx, backfill.RecordDeployableUnitReopenFingerprintQuery,
		workItemID, claimedAt.UTC(), array.StringArray(repoIDs), fingerprint.Value,
		reducercontract.DeployableUnitCorrelationLogicVersion,
	)
	if err != nil {
		return fmt.Errorf("record deployable unit reopen fingerprint: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("record deployable unit reopen fingerprint: rows affected: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("record deployable unit reopen fingerprint for %s: %w",
			workItemID, reducercontract.ErrExecutionClaimRejected)
	}
	return nil
}

// InvalidateDeployableUnitReopenFingerprintsForRepos deletes the reopen
// fingerprint rows of every deployable_unit_correlation item whose recorded
// repository set contains any of repoIDs (#8316). Both Repository deleters
// call it after the graph commit: the path-conflict retirement with its
// retired id, the orphan sweep with its swept Repository keys. The graph
// delete and this Postgres delete are not one transaction (separate stores),
// so the call is idempotent best-effort right after the commit: a crash
// between the two is closed by the gap reconciliation, which re-derives the
// same missing-edge set. A missing row always re-opens on the next
// maintenance pass, so deleting a row the next pass would recompute anyway
// only costs one replay. Empty input deletes nothing. It returns the number
// of fingerprint rows deleted.
func (s *RelationshipStore) InvalidateDeployableUnitReopenFingerprintsForRepos(
	ctx context.Context,
	repoIDs []string,
) (int64, error) {
	if len(repoIDs) == 0 {
		return 0, nil
	}
	query := backfill.InvalidateDeployableUnitReopenFingerprintsForReposQuery
	var arg any = array.StringArray(repoIDs)
	if len(repoIDs) == 1 {
		query = backfill.InvalidateDeployableUnitReopenFingerprintsForRepoQuery
		arg = repoIDs[0]
	}
	result, err := s.database.ExecContext(ctx, query, arg)
	if err != nil {
		return 0, fmt.Errorf("invalidate deployable unit reopen fingerprints: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("invalidate deployable unit reopen fingerprints: rows affected: %w", err)
	}
	return affected, nil
}

// ListAllDeployableUnitAdmittedAnchorRepos lists the full distinct source
// repository set with admitted deployable_unit_correlation decisions
// (#8316), for the gap-reconciliation graph probe. It carries no LIMIT:
// the probe batches the set into fixed-size graph round trips instead, so
// no tail anchor starves (#8371 review F1).
func (s *RelationshipStore) ListAllDeployableUnitAdmittedAnchorRepos(
	ctx context.Context,
) ([]string, error) {
	rows, err := s.database.QueryContext(ctx, backfill.ListAllDeployableUnitAdmittedAnchorReposQuery)
	if err != nil {
		return nil, fmt.Errorf("list deployable_unit_correlation admitted anchors: %w", err)
	}
	return backfill.ScanDeployableUnitAdmittedAnchorRepos(rows)
}
