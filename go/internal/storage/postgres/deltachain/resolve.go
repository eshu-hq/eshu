// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// BaseRow is one row returned by BaseQuery: trimmed generation id and status.
type BaseRow struct {
	ID     string
	Status string
}

// BatchRequest is one incremental delta scope to resolve in a batch.
type BatchRequest struct {
	ScopeID      string
	GenerationID string
	Commits      Commits
}

// BatchResolution is one scope's outcome from ResolveBatch.
type BatchResolution struct {
	Chain    []Link
	Refused  *projector.DeltaBaseMissingError
	ProbeErr error
}

// ReadTarget loads one generation's live delta metadata via TargetQuery.
func ReadTarget(ctx context.Context, queryer db.Queryer, scopeID, generationID string) (Target, error) {
	rows, err := queryer.QueryContext(ctx, TargetQuery, scopeID, generationID)
	if err != nil {
		return Target{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		isDelta, deltaIncremental bool
		baseline, unionBase       string
		status, activeGenID       string
	)
	if rows.Next() {
		if scanErr := rows.Scan(&isDelta, &baseline, &unionBase, &deltaIncremental, &status, &activeGenID); scanErr != nil {
			return Target{}, fmt.Errorf("resolve delta union target scan: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		return Target{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	return Target{
		IsDelta:            isDelta,
		DeltaIncremental:   deltaIncremental,
		Commits:            CommitsFor(baseline, unionBase),
		Status:             strings.TrimSpace(status),
		ActiveGenerationID: strings.TrimSpace(activeGenID),
	}, nil
}

// ReadLinks runs ChainQuery for one generation and returns its chronological
// links [F, D1, ..., Dk] (oldest first).
func ReadLinks(ctx context.Context, queryer db.Queryer, scopeID, generationID string) ([]Link, error) {
	rows, err := queryer.QueryContext(ctx, ChainQuery, scopeID, generationID, MaxDepth)
	if err != nil {
		return nil, fmt.Errorf("resolve delta chain: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var chain []Link
	for rows.Next() {
		var link Link
		if scanErr := rows.Scan(&link.GenerationID, &link.IsDelta, &link.Status, &link.SourceCommitSHA); scanErr != nil {
			return nil, fmt.Errorf("resolve delta chain scan: %w", scanErr)
		}
		link.GenerationID = strings.TrimSpace(link.GenerationID)
		link.SourceCommitSHA = strings.TrimSpace(link.SourceCommitSHA)
		chain = append(chain, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve delta chain: %w", err)
	}
	return chain, nil
}

// ReadBatchLinks runs BatchChainQuery for distinct (scope_id, generation_id)
// pairs in one statement and returns chronological links grouped by scope_id.
func ReadBatchLinks(ctx context.Context, queryer db.Queryer, scopeIDs, generationIDs []string) (map[string][]Link, error) {
	rows, err := queryer.QueryContext(ctx, BatchChainQuery, scopeIDs, generationIDs, MaxDepth)
	if err != nil {
		return nil, fmt.Errorf("resolve delta chains batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	chains := make(map[string][]Link, len(scopeIDs))
	for rows.Next() {
		var (
			scopeID string
			link    Link
		)
		if scanErr := rows.Scan(&scopeID, &link.GenerationID, &link.IsDelta, &link.Status, &link.SourceCommitSHA); scanErr != nil {
			return nil, fmt.Errorf("resolve delta chains batch scan: %w", scanErr)
		}
		scopeID = strings.TrimSpace(scopeID)
		link.GenerationID = strings.TrimSpace(link.GenerationID)
		link.SourceCommitSHA = strings.TrimSpace(link.SourceCommitSHA)
		chains[scopeID] = append(chains[scopeID], link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve delta chains batch: %w", err)
	}
	return chains, nil
}

// ReadBases runs BaseQuery for the (scope_id, commit_sha) pairs and returns
// the matching base full generation per scope.
func ReadBases(ctx context.Context, queryer db.Queryer, scopeIDs, commitSHAs []string) (map[string]BaseRow, error) {
	rows, err := queryer.QueryContext(ctx, BaseQuery, scopeIDs, commitSHAs)
	if err != nil {
		return nil, fmt.Errorf("resolve delta union base: %w", err)
	}
	defer func() { _ = rows.Close() }()
	bases := make(map[string]BaseRow, len(scopeIDs))
	for rows.Next() {
		var scopeID, baseID, status string
		if scanErr := rows.Scan(&scopeID, &baseID, &status); scanErr != nil {
			return nil, fmt.Errorf("resolve delta union base scan: %w", scanErr)
		}
		bases[scopeID] = BaseRow{ID: strings.TrimSpace(baseID), Status: status}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve delta union base: %w", err)
	}
	return bases, nil
}

// ReadBasesPruned runs BasePrunedQuery over (scopeHash, generationHash) pairs
// and returns the set of scope IDs for which at least one retention prune event
// exists.
func ReadBasesPruned(
	ctx context.Context,
	queryer db.Queryer,
	scopeHashes, generationHashes []string,
	scopeByHash map[string]string,
) (map[string]bool, error) {
	rows, err := queryer.QueryContext(ctx, BasePrunedQuery, scopeHashes, generationHashes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	pruned := make(map[string]bool, len(scopeHashes))
	for rows.Next() {
		var scopeHash string
		if err := rows.Scan(&scopeHash); err != nil {
			return nil, err
		}
		if scopeID, ok := scopeByHash[scopeHash]; ok {
			pruned[scopeID] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pruned, nil
}

// ProbeSupersededLinks checks generation_retention_events for every superseded
// link in priorLinks ([F, D1, ..., D(k-1)]).
func ProbeSupersededLinks(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	priorLinks []Link,
) (pruned bool, probeErr error) {
	var scopeHashes, genHashes []string
	scopeHash := RetentionHashID("scope", scopeID)
	for _, link := range priorLinks {
		if link.Status != "superseded" {
			continue
		}
		scopeHashes = append(scopeHashes, scopeHash)
		genHashes = append(genHashes, RetentionHashID("generation", link.GenerationID))
	}
	if len(scopeHashes) == 0 {
		return false, nil
	}
	prunedByScope, err := ReadBasesPruned(
		ctx, queryer, scopeHashes, genHashes, map[string]string{scopeHash: scopeID},
	)
	if err != nil {
		return false, err
	}
	return prunedByScope[scopeID], nil
}

// Resolve resolves and retention-verifies the chronological chain
// [F, D1, ..., Dk] for a single incremental delta generation.
func Resolve(
	ctx context.Context,
	queryer db.Queryer,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	commits Commits,
) (chain []Link, refused *projector.DeltaBaseMissingError, probeErr error, err error) {
	links, err := ReadLinks(ctx, queryer, scopeID, generationID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !Valid(links, generationID, commits) {
		return nil, BaseMissing(scopeID, generationID, commits), nil, nil
	}
	pruned, pErr := ProbeSupersededLinks(ctx, queryer, scopeID, links[:len(links)-1])
	if pErr != nil {
		if logger != nil {
			logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(scopeID),
				slog.String("generation_id", generationID),
				slog.Any("probe_error", pErr))
		}
		return nil, BaseMissing(scopeID, generationID, commits), pErr, nil
	}
	if pruned {
		return nil, BaseMissing(scopeID, generationID, commits), nil, nil
	}
	return links, nil, nil, nil
}

// ResolveBatch resolves and retention-verifies any number of distinct
// incremental delta scopes in at most two SQL statements: one BatchChainQuery
// over all requests, followed by at most one BasePrunedQuery over all
// superseded prior links across all valid chains.
func ResolveBatch(
	ctx context.Context,
	queryer db.Queryer,
	logger *slog.Logger,
	requests []BatchRequest,
) (map[string]BatchResolution, error) {
	resolved := make(map[string]BatchResolution, len(requests))
	if len(requests) == 0 {
		return resolved, nil
	}
	scopeIDs := make([]string, 0, len(requests))
	genIDs := make([]string, 0, len(requests))
	for _, req := range requests {
		if _, dup := resolved[req.ScopeID]; dup {
			return nil, fmt.Errorf("resolve delta chains batch: scope %q requested twice", req.ScopeID)
		}
		resolved[req.ScopeID] = BatchResolution{}
		scopeIDs = append(scopeIDs, req.ScopeID)
		genIDs = append(genIDs, req.GenerationID)
	}
	chainsByScope, err := ReadBatchLinks(ctx, queryer, scopeIDs, genIDs)
	if err != nil {
		return nil, err
	}
	var (
		scopeHashes    []string
		genHashes      []string
		scopeByHash    = make(map[string]string, len(requests))
		probedRequests []BatchRequest
	)
	for _, req := range requests {
		links := chainsByScope[req.ScopeID]
		if !Valid(links, req.GenerationID, req.Commits) {
			resolved[req.ScopeID] = BatchResolution{Refused: BaseMissing(req.ScopeID, req.GenerationID, req.Commits)}
			continue
		}
		resolved[req.ScopeID] = BatchResolution{Chain: links}
		scopeHash := RetentionHashID("scope", req.ScopeID)
		hasSuperseded := false
		for _, prior := range links[:len(links)-1] {
			if prior.Status != "superseded" {
				continue
			}
			hasSuperseded = true
			scopeHashes = append(scopeHashes, scopeHash)
			genHashes = append(genHashes, RetentionHashID("generation", prior.GenerationID))
		}
		if hasSuperseded {
			scopeByHash[scopeHash] = req.ScopeID
			probedRequests = append(probedRequests, req)
		}
	}
	if len(scopeHashes) == 0 {
		return resolved, nil
	}
	prunedByScope, probeErr := ReadBasesPruned(ctx, queryer, scopeHashes, genHashes, scopeByHash)
	for _, req := range probedRequests {
		if probeErr == nil && !prunedByScope[req.ScopeID] {
			continue
		}
		if probeErr != nil && logger != nil {
			logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(req.ScopeID),
				slog.String("generation_id", req.GenerationID),
				slog.Any("probe_error", probeErr))
		}
		resolved[req.ScopeID] = BatchResolution{
			Refused:  BaseMissing(req.ScopeID, req.GenerationID, req.Commits),
			ProbeErr: probeErr,
		}
	}
	return resolved, nil
}

// PriorGenerationIDs returns the generation IDs of [F, D1, ..., D(k-1)] from a
// resolved chain [F, D1, ..., Dk].
func PriorGenerationIDs(chain []Link) []string {
	if len(chain) <= 1 {
		return nil
	}
	ids := make([]string, 0, len(chain)-1)
	for _, link := range chain[:len(chain)-1] {
		ids = append(ids, link.GenerationID)
	}
	return ids
}

const activeDeltaForChainDepthQuery = `
SELECT generation_id,
       is_delta,
       COALESCE(delta_baseline_commit_sha, ''),
       COALESCE(delta_union_base_commit_sha, '')
FROM scope_generations
WHERE scope_id = $1
  AND status = 'active'
  AND activated_at IS NOT NULL
LIMIT 1
`

// ActiveChainDepth returns the number of consecutive delta generations on top
// of the root full generation for scopeID's active generation. Returns 0 when
// the scope has no active generation or its active generation is full. Returns
// MaxDepth fail-closed when an active delta's chain cannot reach a valid full
// base within MaxDepth hops.
func ActiveChainDepth(ctx context.Context, queryer db.Queryer, scopeID string) (int, error) {
	if queryer == nil || strings.TrimSpace(scopeID) == "" {
		return 0, nil
	}
	rows, err := queryer.QueryContext(ctx, activeDeltaForChainDepthQuery, scopeID)
	if err != nil {
		return 0, fmt.Errorf("read active generation for delta chain depth: %w", err)
	}
	var (
		generationID        string
		isDelta             bool
		baseline, unionBase string
	)
	found := false
	if rows.Next() {
		found = true
		if scanErr := rows.Scan(&generationID, &isDelta, &baseline, &unionBase); scanErr != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan active generation for delta chain depth: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("iterate active generation for delta chain depth: %w", err)
	}
	_ = rows.Close()
	if !found || !isDelta {
		return 0, nil
	}
	generationID = strings.TrimSpace(generationID)
	links, err := ReadLinks(ctx, queryer, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	if !Valid(links, generationID, CommitsFor(baseline, unionBase)) {
		return MaxDepth, nil
	}
	return len(links) - 1, nil
}
