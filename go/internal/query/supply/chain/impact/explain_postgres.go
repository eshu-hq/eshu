// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var (
	// ErrExplanationNotFound means the bounded explain scope
	// did not match an active reducer-owned impact finding.
	ErrExplanationNotFound = errors.New("supply chain impact explanation not found")
	// ErrExplanationAmbiguous means the bounded explain scope
	// matched more than one active finding and needs a narrower anchor.
	ErrExplanationAmbiguous = errors.New("supply chain impact explanation scope is ambiguous")
)

type supplyChainImpactExplanationAmbiguousError struct {
	candidateCount int
}

func (e *supplyChainImpactExplanationAmbiguousError) Error() string {
	return ErrExplanationAmbiguous.Error()
}

func (e *supplyChainImpactExplanationAmbiguousError) Is(target error) bool {
	return target == ErrExplanationAmbiguous
}

func newSupplyChainImpactExplanationAmbiguousError(candidateCount int) error {
	if candidateCount < 2 {
		candidateCount = 2
	}
	return &supplyChainImpactExplanationAmbiguousError{candidateCount: candidateCount}
}

// ExplanationAmbiguousCandidateCount reports how many candidates an
// ambiguous-scope explain error matched, or 0 when err is not that error.
func ExplanationAmbiguousCandidateCount(err error) int {
	var ambiguous *supplyChainImpactExplanationAmbiguousError
	if errors.As(err, &ambiguous) && ambiguous.candidateCount > 0 {
		return ambiguous.candidateCount
	}
	if errors.Is(err, ErrExplanationAmbiguous) {
		return 2
	}
	return 0
}

// ExplainSupplyChainImpact returns exactly one active impact finding plus the
// evidence fact previews referenced by the finding.
func (s PostgresFindingStore) ExplainSupplyChainImpact(
	ctx context.Context,
	filter packet.ExplanationFilter,
) (ExplanationRow, error) {
	if s.DB == nil && s.reader == nil {
		return ExplanationRow{}, fmt.Errorf("supply chain impact finding database is required")
	}
	filter = TrimExplanationFilter(filter)
	if !filter.HasBoundedScope() {
		return ExplanationRow{}, fmt.Errorf("finding_id or advisory/cve plus package, repository, or subject digest is required")
	}
	readStore, commit, err := s.explanationSnapshot(ctx)
	if err != nil {
		return ExplanationRow{}, err
	}
	if commit != nil {
		defer func() { _ = commit(false) }()
	}
	args := supplyChainImpactExplanationQueryArgs(ctx, filter, s.Now)
	route := s.explainRoute(filter)
	if route.supports {
		// A lookup the per-support table answers refuses while the table is not
		// ready, inside the same snapshot as the read; there is no fallback.
		if err := readStore.requireSupportsReady(ctx); err != nil {
			return ExplanationRow{}, err
		}
	}
	query, queryRoute := route.selector, route.selectorRoute
	if filter.FindingID != "" {
		query, queryRoute = route.publicID, route.publicIDRoute
	}
	findings, err := readStore.loadExplanationFindingsByRoute(ctx, queryRoute, query, args)
	if err != nil {
		return ExplanationRow{}, err
	}
	if filter.FindingID != "" && len(findings) == 0 {
		findings, err = readStore.loadExplanationFindingsByRoute(ctx, route.selectorRoute, route.selector, args)
		if err != nil {
			return ExplanationRow{}, err
		}
	}
	switch len(findings) {
	case 0:
		return ExplanationRow{}, ErrExplanationNotFound
	case 1:
	default:
		return ExplanationRow{}, newSupplyChainImpactExplanationAmbiguousError(len(findings))
	}
	evidence, evidenceTruncated, err := readStore.loadSupplyChainImpactAuthorizedEvidenceFacts(ctx, findings[0].factID, findings[0].finding.EvidenceFactIDs)
	if err != nil {
		return ExplanationRow{}, err
	}
	if commit != nil {
		if err := commit(true); err != nil {
			return ExplanationRow{}, fmt.Errorf("commit supply chain impact explanation snapshot: %w", err)
		}
	}
	return ExplanationRow{
		Finding:                findings[0].finding,
		EvidenceFacts:          evidence,
		EvidenceFactsTruncated: evidenceTruncated,
	}, nil
}

type supplyChainImpactExplanationCandidate struct {
	factID  string
	finding FindingRow
}

// explanationSnapshot holds winner selection and evidence hydration on one
// physical repeatable-read snapshot when the read port supports transactions.
func (s PostgresFindingStore) explanationSnapshot(
	ctx context.Context,
) (PostgresFindingStore, func(bool) error, error) {
	if beginner, ok := s.reader.(db.ReadSnapshotBeginner); ok {
		tx, err := beginner.BeginReadOnlySnapshot(ctx)
		if err != nil {
			return s, nil, fmt.Errorf("begin supply chain impact explanation snapshot: %w", err)
		}
		s.reader = tx
		s.inSnapshot = true
		return s, func(success bool) error {
			if success {
				return tx.Commit()
			}
			return tx.Rollback()
		}, nil
	}
	if beginner, ok := s.DB.(readinessTransactionStarter); ok {
		tx, err := beginner.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil {
			return s, nil, fmt.Errorf("begin supply chain impact explanation snapshot: %w", err)
		}
		s.reader = legacyFindingQueryer{database: tx}
		s.inSnapshot = true
		return s, func(success bool) error {
			if success {
				return tx.Commit()
			}
			return tx.Rollback()
		}, nil
	}
	// Legacy test doubles expose only QueryContext; derived candidates remain
	// closed until the protected publication writer is available.
	return s, nil, nil
}

// loadExplanationFindingsByRoute counts one explain statement under its route and
// times it, then runs it.
func (s PostgresFindingStore) loadExplanationFindingsByRoute(
	ctx context.Context,
	route ReadRoute,
	query string,
	args []any,
) ([]supplyChainImpactExplanationCandidate, error) {
	defer observeRoute(ctx, s.Instruments, route)()
	if route == RouteSupportsSelector && s.inSnapshot {
		// The decide-first statement does 2 to a few dozen rows of work, but its plan cost is an
		// estimate over branches that never run and can pass jit_above_cost; JIT then spends more
		// compiling than the statement runs (lab: 106 ms of 117 ms). Off for this transaction only,
		// set in the snapshot already open, right before this statement, and gone at its commit or
		// rollback (arbiter ruling item-f-identity 4.1). The other explain statements are untouched.
		if err := s.switchSnapshotJITOff(ctx); err != nil {
			return nil, err
		}
	}
	return s.loadSupplyChainImpactExplanationFindings(ctx, query, args)
}

// switchSnapshotJITOff runs the transaction-local jit switch on the explain snapshot.
func (s PostgresFindingStore) switchSnapshotJITOff(ctx context.Context) error {
	rows, err := s.queryer().QueryContext(ctx, jitOffSQL)
	if err != nil {
		return fmt.Errorf("set jit off for the explain snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("set jit off for the explain snapshot: %w", err)
	}
	return nil
}

func (s PostgresFindingStore) loadSupplyChainImpactExplanationFindings(
	ctx context.Context,
	query string,
	args []any,
) ([]supplyChainImpactExplanationCandidate, error) {
	rows, err := s.queryer().QueryContext(
		ctx,
		query,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("explain supply chain impact finding: %w", err)
	}
	defer func() { _ = rows.Close() }()

	findings := make([]supplyChainImpactExplanationCandidate, 0, 2)
	for rows.Next() {
		var factID string
		var sourceConfidence string
		var payloadBytes []byte
		if err := rows.Scan(&factID, &sourceConfidence, &payloadBytes); err != nil {
			return nil, fmt.Errorf("explain supply chain impact finding: %w", err)
		}
		finding, err := DecodeFindingRow(factID, sourceConfidence, payloadBytes)
		if err != nil {
			return nil, err
		}
		findings = append(findings, supplyChainImpactExplanationCandidate{factID: factID, finding: finding})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("explain supply chain impact finding: %w", err)
	}
	return findings, nil
}

// loadSupplyChainImpactAuthorizedEvidenceFacts hydrates at most
// ExplanationListLimit of the finding's referenced evidence facts, ordered by
// fact id. The bool is true when more evidence was referenced than returned.
func (s PostgresFindingStore) loadSupplyChainImpactAuthorizedEvidenceFacts(
	ctx context.Context, findingFactID string, factIDs []string,
) ([]EvidenceFact, bool, error) {
	return s.loadSupplyChainImpactEvidenceFactsQuery(
		ctx, explainSupplyChainImpactAuthorizedEvidenceFactsQuery, factIDs, findingFactID)
}

// loadSupplyChainImpactEvidenceFacts is the association-free variant of the
// authorized load, with the same bound.
func (s PostgresFindingStore) loadSupplyChainImpactEvidenceFacts(
	ctx context.Context, factIDs []string,
) ([]EvidenceFact, bool, error) {
	return s.loadSupplyChainImpactEvidenceFactsQuery(ctx, explainSupplyChainImpactEvidenceFactsQuery, factIDs)
}

// loadSupplyChainImpactEvidenceFactsQuery runs one evidence statement taking
// leading, the bounded id array, and a row limit of ExplanationListLimit+1. It
// keeps at most ExplanationListLimit rows; the extra row only proves truncation.
func (s PostgresFindingStore) loadSupplyChainImpactEvidenceFactsQuery(
	ctx context.Context, query string, factIDs []string, leading ...any,
) ([]EvidenceFact, bool, error) {
	ids, idsTruncated := boundedExplanationFactIDs(factIDs)
	if len(ids) == 0 {
		return nil, false, nil
	}
	args := append(leading, array.Of(ids), ExplanationListLimit+1)
	rows, err := s.queryer().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("explain supply chain impact evidence facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]EvidenceFact, 0, min(len(ids), ExplanationListLimit))
	truncated := idsTruncated
	for rows.Next() {
		if len(out) == ExplanationListLimit {
			truncated = true
			break
		}
		var fact EvidenceFact
		var sourceSystem sql.NullString
		var sourceConfidence sql.NullString
		var observedAt sql.NullTime
		var schemaVersion sql.NullString
		var payloadBytes []byte
		if err := rows.Scan(
			&fact.FactID,
			&fact.FactKind,
			&sourceSystem,
			&sourceConfidence,
			&observedAt,
			&schemaVersion,
			&payloadBytes,
		); err != nil {
			return nil, false, fmt.Errorf("explain supply chain impact evidence facts: %w", err)
		}
		if sourceSystem.Valid {
			fact.SourceSystem = sourceSystem.String
		}
		if sourceConfidence.Valid {
			fact.SourceConfidence = sourceConfidence.String
		}
		if schemaVersion.Valid {
			fact.SchemaVersion = schemaVersion.String
		}
		if observedAt.Valid {
			fact.ObservedAt = observedAt.Time.UTC()
		}
		if err := json.Unmarshal(payloadBytes, &fact.Payload); err != nil {
			return nil, false, fmt.Errorf("decode supply chain impact evidence fact %q: %w", fact.FactID, err)
		}
		out = append(out, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("explain supply chain impact evidence facts: %w", err)
	}
	return out, truncated, nil
}

// ExplainFindingByPublicIDQuery explains one finding anchored on its exact
// public finding_id, never falling back to a canonical-key candidate match.
var ExplainFindingByPublicIDQuery = supplyChainImpactReadModeSQL(buildExplainSupplyChainImpactFindingQuery(
	`
    AND fact.payload->>'finding_id' = $2`,
	"",
), false)

// ExplainFindingQuery explains a finding from a caller-supplied identifier
// that may be a fact id, finding id, or canonical key: an empty $2 applies
// no identifier filter (every finding in the bounded scope matches), and a
// non-empty $2 matches a direct fact id, finding id, or canonical key, OR'd
// together with a canonical-key candidate match rather than falling back to
// it. Without a finding_id the store runs this query directly; with one it
// tries ExplainFindingByPublicIDQuery first and falls back to this query
// only when that finds nothing.
var ExplainFindingQuery = supplyChainImpactReadModeSQL(buildExplainSupplyChainImpactFindingQuery(
	"",
	`
  WHERE $2 = ''
     OR fact_id = $2
     OR finding_id = $2
     OR canonical_key = $2
     OR canonical_key IN (
          SELECT canonical_key
          FROM authorized_source_candidates AS identity_candidate
          WHERE identity_candidate.fact_id = $2
        )`,
), false)

func buildExplainSupplyChainImpactFindingQuery(
	authorizedSourcePredicate string,
	sourceCandidatePredicate string,
) string {
	return `
WITH ` + supplyChainImpactRuntimeFilterCTE("$9", "$8", "''", "$11", "$12") + `,
authorized_source_candidates AS NOT MATERIALIZED (
  SELECT fact.fact_id,
         fact.scope_id,
         ` + supplyChainImpactPublicFindingIDSQL + ` AS finding_id,
         fact.source_confidence,
         fact.payload,
         COALESCE(NULLIF(fact.payload->>'suppression_state', ''), 'active') AS suppression_state,
         COALESCE(NULLIF(fact.payload->>'priority_score', '')::int, 0) AS priority_score,
         ` + supplyChainImpactPayloadFindingIDPresentSQL + ` AS has_payload_finding_id,
         (COALESCE(fact.payload->>'known_exploited', 'false') = 'true') AS known_exploited,
         ` + supplyChainImpactProtectedSourceCanonicalKeySQL + ` AS canonical_key
  FROM fact_records AS fact
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = fact.scope_id
   AND scope.active_generation_id = fact.generation_id
  JOIN scope_generations AS generation
    ON generation.scope_id = fact.scope_id
   AND generation.generation_id = fact.generation_id
` + supplyChainImpactProtectedSourceJoinsSQL + `
  WHERE fact.fact_kind = $1
    AND fact.domain_family = 'reducer_derived'
    AND fact.is_tombstone = FALSE
    AND generation.status = 'active'
    AND fact.scope_id <> '` + supplyChainImpactOperatorSuppressionScopeID + `'
` + supplyChainImpactProtectedSourcePredicateSQL("$14", "$15", "$16", "$17", "$18", "$19", "$12", "$13") + `
    AND ($3 = '' OR fact.payload->>'advisory_id' = $3 OR fact.payload->>'cve_id' = $3)
    AND ($4 = '' OR fact.payload->>'cve_id' = $4)
    AND ($5 = '' OR fact.payload->>'package_id' = $5)
    AND ($6 = '' OR fact.payload->>'repository_id' = $6)
    AND ($7 = '' OR fact.payload->>'subject_digest' = $7)
` + supplyChainImpactRuntimeFilterPredicate("fact.payload->>'repository_id'", "fact.payload->>'subject_digest'", "$9", "$8", "''") + `
    AND ($10 = '' OR fact.payload->>'image_ref' = $10)
    AND (
      (COALESCE(cardinality($11::text[]), 0) = 0 AND COALESCE(cardinality($12::text[]), 0) = 0)
      OR fact.payload->>'repository_id' = ANY($11::text[])
      OR fact.scope_id = ANY($12::text[])
      OR finding_class.source_class = 'derived'
    )
` + authorizedSourcePredicate + `
),
source_candidates AS MATERIALIZED (
  SELECT *
  FROM authorized_source_candidates
` + sourceCandidatePredicate + `
),
` + supplyChainImpactBoundedOperatorCandidatesCTE("$1") + `,
` + supplyChainImpactSplitCanonicalWinnerCTEs("$13::timestamptz") + `,
canonical_facts AS (
  SELECT finding_id, source_confidence, payload
  FROM canonical_winners
)
SELECT finding_id, source_confidence, payload
FROM canonical_facts
ORDER BY finding_id ASC
LIMIT 2
`
}

func supplyChainImpactExplanationQueryArgs(
	ctx context.Context,
	filter packet.ExplanationFilter,
	now func() time.Time,
) []any {
	args := []any{
		FindingFactKind,
		filter.FindingID,
		filter.AdvisoryID,
		filter.CVEID,
		filter.PackageID,
		filter.RepositoryID,
		filter.SubjectDigest,
		filter.WorkloadID,
		filter.ServiceID,
		filter.ImageRef,
		array.Of(filter.AllowedRepositoryIDs),
		array.Of(filter.AllowedScopeIDs),
		SuppressionReadAt(now),
	}
	return append(args, supplyChainImpactCallerAuthorizationArgs(ctx)...)
}

const explainSupplyChainImpactAuthorizedEvidenceFactsQuery = `
SELECT fact.fact_id, fact.fact_kind, fact.source_system, fact.source_confidence, fact.observed_at, fact.schema_version, fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
LEFT JOIN scanner_image_result_fact_associations AS finding_association
  ON finding_association.finding_fact_id = $1
WHERE fact.fact_id = ANY($2::text[])
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND (finding_association.finding_fact_id IS NULL OR EXISTS (
    SELECT 1 FROM scanner_image_result_evidence_associations AS evidence_link
    WHERE evidence_link.finding_fact_id = $1
      AND evidence_link.publication_id = finding_association.publication_id
      AND evidence_link.evidence_fact_id = fact.fact_id
      AND ((evidence_link.evidence_class = 'scan_intrinsic'
            AND fact.scope_id = finding_association.scan_scope_id
            AND fact.generation_id = finding_association.scan_generation_id)
        OR (evidence_link.evidence_class = 'advisory'
            AND EXISTS (
              SELECT 1 FROM scanner_image_result_advisory_dependencies AS dependency
              WHERE dependency.publication_id = finding_association.publication_id
                AND dependency.authority_kind = evidence_link.authority_kind
                AND dependency.authority_id = evidence_link.authority_id
                AND dependency.authority_epoch = evidence_link.authority_epoch
                AND fact.scope_id = dependency.advisory_scope_id
                AND fact.generation_id = dependency.advisory_generation_id)))))
ORDER BY fact.fact_id ASC
LIMIT $3
`

const explainSupplyChainImpactEvidenceFactsQuery = `
SELECT fact.fact_id, fact.fact_kind, fact.source_system, fact.source_confidence, fact.observed_at, fact.schema_version, fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_id = ANY($1::text[])
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
ORDER BY fact.fact_id ASC
LIMIT $2
`
