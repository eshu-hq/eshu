// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// MaxDeltaChainDepth is the maximum number of incremental delta generations
// [D1, ..., Dk] permitted over one base full generation F before a collector
// must re-root with a full snapshot and readers fail closed.
const MaxDeltaChainDepth = deltachain.MaxDepth

const (
	deltaUnionBaseQuery            = deltachain.BaseQuery
	deltaUnionBasePrunedQuery      = deltachain.BasePrunedQuery
	deltaReadReasonNoBaseline      = deltachain.ReasonNoBaseline
	deltaReadReasonBaseMissing     = deltachain.ReasonBaseMissing
	deltaReadReasonBasePruned      = deltachain.ReasonBasePruned
	deltaReadReasonBaseProbeFailed = deltachain.ReasonBaseProbeFailed
	deltaReadReasonScopeMismatch   = deltachain.ReasonScopeMismatch
	deltaReadReasonBaseEmpty       = deltachain.ReasonBaseEmpty
)

// deltaBaseRequest is one legacy cumulative delta whose base full generation
// resolves at its union-base commit.
type deltaBaseRequest struct {
	scopeID      string
	generationID string
	commits      deltachain.Commits
}

// deltaBaseResolution is one request's outcome: the base generation id, or
// the fail-closed refusal when the base is missing, pruned, or unconfirmed.
type deltaBaseResolution struct {
	baseID   string
	refused  *projector.DeltaBaseMissingError
	probeErr error
}

// resolveDeltaBaseAtCommit returns the newest projected full generation at
// commits.UnionBase, the base a delta overlays at projection (#8780: the
// union-base commit, COALESCEd to the baseline for a legacy delta). The #8750
// destructive-successor guard sizes a delta against the same base through
// this helper, so the guard and the projector cannot disagree on it.
func (s FactStore) resolveDeltaBaseAtCommit(ctx context.Context, scopeID, generationID string, commits deltachain.Commits) (string, error) {
	resolved, err := s.resolveDeltaBases(ctx, []deltaBaseRequest{{scopeID: scopeID, generationID: generationID, commits: commits}})
	if err != nil {
		return "", err
	}
	resolution := resolved[scopeID]
	if resolution.refused != nil {
		return "", resolution.refused
	}
	return resolution.baseID, nil
}

// resolveDeltaBases resolves every request's base by the #7797 rule with at
// most two statements, whatever the request count: one base lookup, then one
// retention probe over the superseded bases. Scope ids must be distinct.
func (s FactStore) resolveDeltaBases(ctx context.Context, requests []deltaBaseRequest) (map[string]deltaBaseResolution, error) {
	overlayReqs := make([]factoverlay.LegacyBaseRequest, len(requests))
	for i, request := range requests {
		overlayReqs[i] = factoverlay.LegacyBaseRequest{
			ScopeID:      request.scopeID,
			GenerationID: request.generationID,
			Commits:      request.commits,
		}
	}
	resolved, err := factoverlay.ResolveLegacyBases(ctx, s.overlayEnv(), overlayReqs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]deltaBaseResolution, len(resolved))
	for scopeID, resolution := range resolved {
		out[scopeID] = deltaBaseResolution{
			baseID:   resolution.BaseID,
			refused:  resolution.Refused,
			probeErr: resolution.ProbeErr,
		}
	}
	return out, nil
}

const priorChainFactsPresentQuery = `
SELECT g.generation_id
FROM unnest($2::text[]) AS g(generation_id)
WHERE EXISTS (
	SELECT 1
	FROM fact_records f
	WHERE f.scope_id = $1
	  AND f.generation_id = g.generation_id
)
`

// verifyPriorChainFactsPresent checks in one short-circuiting EXISTS query
// (O(len(priorIDs)) index probes, stopping at the first matching tuple per
// generation without scanning all base rows or reading payload bytes) that
// every prior generation in priorIDs still has at least one row in
// fact_records. If a base full or intermediate link's facts were drained or
// pruned without a retention event, fast-path projection fails closed with
// DeltaBaseMissingError instead of writing a partial overlay.
func (s FactStore) verifyPriorChainFactsPresent(
	ctx context.Context,
	scopeID string,
	priorIDs []string,
) (bool, error) {
	if len(priorIDs) == 0 {
		return true, nil
	}
	rows, err := s.database.QueryContext(ctx, priorChainFactsPresentQuery, scopeID, priorIDs)
	if err != nil {
		return false, fmt.Errorf("verify delta chain prior facts present: %w", err)
	}
	defer func() { _ = rows.Close() }()

	present := make(map[string]struct{}, len(priorIDs))
	for rows.Next() {
		var genID string
		if scanErr := rows.Scan(&genID); scanErr != nil {
			return false, fmt.Errorf("scan delta chain prior facts present: %w", scanErr)
		}
		present[strings.TrimSpace(genID)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate delta chain prior facts present: %w", err)
	}
	for _, wantID := range priorIDs {
		if _, ok := present[wantID]; !ok {
			return false, nil
		}
	}
	return true, nil
}

// ensureFastPathPriorFactsPresent verifies every prior link in chain still has
// facts in fact_records, recording metrics and returning DeltaBaseMissingError
// when a base full or intermediate link's rows were drained.
func (s FactStore) ensureFastPathPriorFactsPresent(
	ctx context.Context,
	scopeID, generationID string,
	chain []deltachain.Link,
	commits deltachain.Commits,
	deltaFactCount int,
) error {
	present, err := s.verifyPriorChainFactsPresent(ctx, scopeID, deltachain.PriorGenerationIDs(chain))
	if err != nil {
		s.recordDeltaUnion(ctx, scopeID, generationID, commits, projector.DeltaUnionResolveFailed, 0, deltaFactCount, 0)
		return err
	}
	if !present {
		s.recordDeltaUnionRefused(ctx, scopeID, generationID, commits, deltaFactCount)
		return deltachain.BaseMissing(scopeID, generationID, commits)
	}
	return nil
}

// LoadProjectionFactsFullUnion loads work via the full delta chain union
// (bypassing the fast path), used when the canonical graph lacks the
// predecessor repository (e.g. after a graph wipe or cold rebuild).
func (s FactStore) LoadProjectionFactsFullUnion(
	ctx context.Context,
	work projector.ScopeGenerationWork,
) (projector.ProjectionFacts[facts.Envelope], error) {
	return s.loadUnionWithMode(ctx, work.Scope.ScopeID, work.Generation.GenerationID, work.Generation.Status, false)
}
