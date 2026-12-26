// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// MaxDeltaChainDepth is the maximum number of incremental delta generations
// [D1, ..., Dk] permitted over one base full generation F before a collector
// must re-root with a full snapshot and readers fail closed.
const MaxDeltaChainDepth = 32

// deltaUnionChainQuery resolves the chronological lineage [F, D1, ..., Dk] of
// one incremental delta generation ($1 scope_id, $2 generation_id) with a hard
// hop cap ($3 = MaxDeltaChainDepth, yielding at most MaxDeltaChainDepth + 1 = 33
// nodes). Predecessor edges step strictly backward in activation chronology
// (activated_at, generation_id) — or from a pending target (activated_at IS NULL)
// to the active / newest activated predecessor — and the recursive CTE guards
// against cycles via a visited generation_id array. Fenced incremental deltas
// follow delta_baseline_commit_sha -> source_commit_sha and terminate at
// is_delta = false AND source_commit_sha = union_base; unfenced incremental
// filesystem deltas (empty commit SHAs with delta_incremental = true) walk
// backward by (activated_at, generation_id) to the newest prior activated full F.
const deltaUnionChainQuery = `
WITH RECURSIVE target AS (
    SELECT scope_id,
           generation_id,
           is_delta,
           status,
           activated_at,
           COALESCE(source_commit_sha, '') AS source_commit_sha,
           COALESCE(NULLIF(BTRIM(delta_baseline_commit_sha), ''), '') AS baseline_sha,
           COALESCE(NULLIF(BTRIM(delta_union_base_commit_sha), ''), NULLIF(BTRIM(delta_baseline_commit_sha), ''), '') AS union_base_sha
    FROM scope_generations
    WHERE scope_id = $1
      AND generation_id = $2
),
root_floor AS (
    SELECT g.activated_at AS floor_activated_at
    FROM scope_generations AS g
    JOIN target AS t ON t.scope_id = g.scope_id
    WHERE g.is_delta = false
      AND g.activated_at IS NOT NULL
      AND g.status IN ('active', 'completed', 'superseded')
      AND (
          t.activated_at IS NULL
          OR g.activated_at < t.activated_at
          OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
      )
      AND (t.union_base_sha = '' OR COALESCE(g.source_commit_sha, '') = t.union_base_sha)
    ORDER BY g.activated_at DESC, g.generation_id DESC
    LIMIT 1
),
candidates AS MATERIALIZED (
    SELECT
        g.generation_id,
        g.is_delta,
        g.status,
        g.activated_at,
        COALESCE(g.source_commit_sha, '') AS source_commit_sha,
        COALESCE(NULLIF(BTRIM(g.delta_baseline_commit_sha), ''), '') AS baseline_sha
    FROM scope_generations AS g
    JOIN target AS t ON t.scope_id = g.scope_id
    WHERE g.generation_id = t.generation_id
       OR (
           g.activated_at IS NOT NULL
           AND g.status IN ('active', 'completed', 'superseded')
           AND (
               t.activated_at IS NULL
               OR g.activated_at < t.activated_at
               OR (g.activated_at = t.activated_at AND g.generation_id < t.generation_id)
           )
           AND g.activated_at >= COALESCE((SELECT floor_activated_at FROM root_floor), 'infinity'::timestamptz)
       )
),
edges AS MATERIALIZED (
    SELECT
        cur.generation_id,
        prev.generation_id AS prev_generation_id,
        prev.is_delta AS prev_is_delta,
        prev.status AS prev_status,
        prev.source_commit_sha AS prev_source_commit_sha
    FROM candidates AS cur
    CROSS JOIN target AS t
    JOIN LATERAL (
        SELECT
            g.generation_id,
            g.is_delta,
            g.status,
            g.source_commit_sha
        FROM candidates AS g
        WHERE g.generation_id <> cur.generation_id
          AND g.activated_at IS NOT NULL
          AND g.status IN ('active', 'completed', 'superseded')
          AND (
              cur.activated_at IS NULL
              OR g.activated_at < cur.activated_at
              OR (g.activated_at = cur.activated_at AND g.generation_id < cur.generation_id)
          )
          AND (
              (t.union_base_sha <> '' AND cur.baseline_sha <> '' AND g.source_commit_sha = cur.baseline_sha)
              OR (t.union_base_sha = '' AND cur.baseline_sha = '')
          )
        ORDER BY
            CASE WHEN cur.activated_at IS NULL THEN (g.status = 'active') ELSE false END DESC,
            g.activated_at DESC,
            g.generation_id DESC
        LIMIT 1
    ) AS prev ON true
    WHERE cur.is_delta = true
),
chain AS (
    SELECT
        t.generation_id,
        t.is_delta,
        t.status,
        t.source_commit_sha,
        0 AS depth,
        ARRAY[t.generation_id]::text[] AS visited
    FROM target AS t
    UNION ALL
    SELECT
        e.prev_generation_id,
        e.prev_is_delta,
        e.prev_status,
        e.prev_source_commit_sha,
        cur.depth + 1,
        cur.visited || e.prev_generation_id
    FROM chain AS cur
    JOIN edges AS e
      ON e.generation_id = cur.generation_id
    WHERE cur.is_delta = true
      AND cur.depth < $3
      AND NOT (e.prev_generation_id = ANY(cur.visited))
)
SELECT generation_id, is_delta, status, source_commit_sha
FROM chain
ORDER BY depth DESC
`

// deltaChainLink is one generation in a resolved chronological chain
// [F, D1, ..., Dk], where index 0 is the root full generation F and the last
// element is the target delta Dk.
type deltaChainLink struct {
	generationID    string
	isDelta         bool
	status          string
	sourceCommitSHA string
}

// readDeltaChainLinks runs deltaUnionChainQuery and returns the chronological
// chain [F, D1, ..., Dk] (oldest first). Callers validate termination and
// retention survival via resolveDeltaChainWithQueryer.
func readDeltaChainLinks(ctx context.Context, queryer db.Queryer, scopeID, generationID string) ([]deltaChainLink, error) {
	rows, err := queryer.QueryContext(ctx, deltaUnionChainQuery, scopeID, generationID, MaxDeltaChainDepth)
	if err != nil {
		return nil, fmt.Errorf("resolve delta chain: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var chain []deltaChainLink
	for rows.Next() {
		var link deltaChainLink
		if scanErr := rows.Scan(&link.generationID, &link.isDelta, &link.status, &link.sourceCommitSHA); scanErr != nil {
			return nil, fmt.Errorf("resolve delta chain scan: %w", scanErr)
		}
		link.generationID = strings.TrimSpace(link.generationID)
		link.sourceCommitSHA = strings.TrimSpace(link.sourceCommitSHA)
		chain = append(chain, link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve delta chain: %w", err)
	}
	return chain, nil
}

// probeSupersededChainLinks checks generation_retention_events for every
// superseded link in priorLinks ([F, D1, ..., D(k-1)]). Returns pruned=true
// if any link was pruned, or probeErr on a retention probe query failure.
func probeSupersededChainLinks(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	priorLinks []deltaChainLink,
) (pruned bool, probeErr error) {
	var scopeHashes, genHashes []string
	scopeHash := retentionHashID("scope", scopeID)
	for _, link := range priorLinks {
		if link.status != "superseded" {
			continue
		}
		scopeHashes = append(scopeHashes, scopeHash)
		genHashes = append(genHashes, retentionHashID("generation", link.generationID))
	}
	if len(scopeHashes) == 0 {
		return false, nil
	}
	prunedByScope, err := readDeltaUnionBasesPrunedWithQueryer(
		ctx, queryer, scopeHashes, genHashes, map[string]string{scopeHash: scopeID},
	)
	if err != nil {
		return false, err
	}
	return prunedByScope[scopeID], nil
}

// resolveDeltaChainWithQueryer resolves and retention-verifies the full
// chronological chain [F, D1, ..., Dk] for a single incremental delta
// generation. It fails closed with *projector.DeltaBaseMissingError if the
// chain is empty, shorter than 2, exceeds MaxDeltaChainDepth+1, does not root
// at a non-delta generation matching union_base (when fenced), has duplicate
// generation IDs, or has any superseded link pruned (or unconfirmed due to a
// probe error).
func resolveDeltaChainWithQueryer(
	ctx context.Context,
	queryer db.Queryer,
	logger *slog.Logger,
	scopeID string,
	generationID string,
	commits deltaUnionCommits,
) (chain []deltaChainLink, refused *projector.DeltaBaseMissingError, probeErr error, err error) {
	links, err := readDeltaChainLinks(ctx, queryer, scopeID, generationID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !validResolvedDeltaChain(links, generationID, commits) {
		return nil, deltaBaseMissing(scopeID, generationID, commits), nil, nil
	}
	pruned, pErr := probeSupersededChainLinks(ctx, queryer, scopeID, links[:len(links)-1])
	if pErr != nil {
		if logger != nil {
			logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(scopeID),
				slog.String("generation_id", generationID),
				slog.Any("probe_error", pErr))
		}
		return nil, deltaBaseMissing(scopeID, generationID, commits), pErr, nil
	}
	if pruned {
		return nil, deltaBaseMissing(scopeID, generationID, commits), nil, nil
	}
	return links, nil, nil, nil
}

func validResolvedDeltaChain(links []deltaChainLink, targetGenerationID string, commits deltaUnionCommits) bool {
	if len(links) < 2 || len(links) > MaxDeltaChainDepth+1 {
		return false
	}
	root := links[0]
	if root.isDelta || root.generationID == "" {
		return false
	}
	if commits.UnionBase != "" && root.sourceCommitSHA != commits.UnionBase {
		return false
	}
	if links[len(links)-1].generationID != targetGenerationID {
		return false
	}
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		if link.generationID == "" {
			return false
		}
		if _, dup := seen[link.generationID]; dup {
			return false
		}
		seen[link.generationID] = struct{}{}
	}
	return true
}

// deltaUnionBaseQuery is the one definition of the #7797 base rule, batched
// over (scope, union-base commit) pairs: for each pair, the newest projected
// full generation at that commit, non-delta, activated (activated_at set, the
// established projected predicate), of a terminal-or-active status. Active
// and completed generations sort before superseded ones: retention only ever
// prunes superseded generations, so an active or completed base is intact by
// construction, while a superseded base needs the retention-event probe
// below. Same-commit generations observe the same tree, so intactness
// outranks recency. A pair with no such generation returns no row. The
// projector and the successor guard bind one pair; a reader binds every
// delta-active scope it reached. Each pair runs the per-scope plan it ran
// before #10003 batched it: a bitmap scan on the scope_id prefix
// (scope_generations_scope_generation_idx on PostgreSQL 18.6) with the other
// predicates as a filter, under a nested loop over the pairs. It carries no
// dedicated index dependency. Performance Evidence:
// (#10003).
const deltaUnionBaseQuery = `
SELECT target.scope_id, base.generation_id, base.status
FROM unnest($1::text[], $2::text[]) AS target(scope_id, union_base_commit_sha)
CROSS JOIN LATERAL (
    SELECT generation_id, status
    FROM scope_generations
    WHERE scope_id = target.scope_id
      AND is_delta = false
      AND activated_at IS NOT NULL
      AND status IN ('active', 'completed', 'superseded')
      AND source_commit_sha = target.union_base_commit_sha
    ORDER BY (status IN ('active', 'completed')) DESC, ingested_at DESC, generation_id DESC
    LIMIT 1
) AS base
`

// deltaUnionBasePrunedQuery probes whether retention ever pruned each
// superseded base generation, by the same hashed identities the retention
// events carry (retentionHashID, computed in Go). It returns the scope hash
// of every pruned pair and is served by
// generation_retention_events_generation_idx. A probe failure is a refusal
// (#8181): the probe cannot confirm a superseded base survived retention
// intact, and overlaying the surviving rows would project a complete-looking
// tree from a possibly half-pruned base. The read fails closed with the
// existing refused outcome, which routes through the reindex watermark path
// so the next selection forces the full re-parse that restores the base. The
// empty-base check in listFactsUnion still catches a fully pruned base when
// the probe is down.
const deltaUnionBasePrunedQuery = `
SELECT target.scope_id_hash
FROM unnest($1::text[], $2::text[]) AS target(scope_id_hash, generation_id_hash)
WHERE EXISTS (
    SELECT 1
    FROM generation_retention_events AS event
    WHERE event.scope_id_hash = target.scope_id_hash
      AND event.generation_id_hash = target.generation_id_hash
)
`

// deltaBaseRequest is one delta whose base full generation resolves at its
// union-base commit.
type deltaBaseRequest struct {
	scopeID      string
	generationID string
	commits      deltaUnionCommits
}

// deltaBaseResolution is one request's outcome: the base generation id, or
// the fail-closed refusal when the base is missing, pruned, or unconfirmed.
// probeErr is set, beside refused, when the refusal came from a failed
// retention-probe statement rather than a recorded prune or a missing base:
// a reader that must not treat a transient fault like a lost base can retry
// on it (#10005). The projector and the successor guard ignore it.
type deltaBaseResolution struct {
	baseID   string
	refused  *projector.DeltaBaseMissingError
	probeErr error
}

// resolveDeltaBaseAtCommit returns the newest projected full generation at
// commits.UnionBase, the base a delta overlays at projection (#8780: the
// union-base commit, COALESCEd to the baseline for a legacy delta). The #8750
// destructive-successor guard sizes a delta against the same base through
// this helper, so the guard and the projector cannot disagree on it. A
// missing, pruned, or unconfirmed base fails closed with
// projector.DeltaBaseMissingError naming generationID and both commits. It is
// resolveDeltaBases for one request: one base lookup, plus one retention
// probe when the base is superseded.
func (s FactStore) resolveDeltaBaseAtCommit(ctx context.Context, scopeID, generationID string, commits deltaUnionCommits) (string, error) {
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
// retention probe over the superseded bases. The result holds one resolution
// per request, keyed by scope id. A base lookup failure fails the whole call;
// a probe failure refuses every superseded base it covered (#8181). Each read
// closes its cursor before the next statement: the destructive-successor
// guard runs these reads on its commit transaction (#8750 window), one
// connection, where pgx refuses a statement while an earlier cursor is open
// ("conn busy"). Scope ids must be distinct.
func (s FactStore) resolveDeltaBases(ctx context.Context, requests []deltaBaseRequest) (map[string]deltaBaseResolution, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	resolved := make(map[string]deltaBaseResolution, len(requests))
	if len(requests) == 0 {
		return resolved, nil
	}
	scopeIDs := make([]string, 0, len(requests))
	commitSHAs := make([]string, 0, len(requests))
	for _, request := range requests {
		if _, dup := resolved[request.scopeID]; dup {
			return nil, fmt.Errorf("resolve delta union base: scope %q requested twice", request.scopeID)
		}
		resolved[request.scopeID] = deltaBaseResolution{}
		scopeIDs = append(scopeIDs, request.scopeID)
		commitSHAs = append(commitSHAs, request.commits.UnionBase)
	}
	bases, err := s.readDeltaUnionBases(ctx, scopeIDs, commitSHAs)
	if err != nil {
		return nil, err
	}
	var superseded []deltaBaseRequest
	for _, request := range requests {
		base := bases[request.scopeID]
		if base.id == "" {
			resolved[request.scopeID] = deltaBaseResolution{refused: deltaBaseMissing(request.scopeID, request.generationID, request.commits)}
			continue
		}
		resolved[request.scopeID] = deltaBaseResolution{baseID: base.id}
		if base.status == "superseded" {
			superseded = append(superseded, request)
		}
	}
	if len(superseded) == 0 {
		return resolved, nil
	}
	pruned, err := s.deltaUnionBasesPruned(ctx, superseded, resolved)
	for _, request := range superseded {
		if err == nil && !pruned[request.scopeID] {
			continue
		}
		if err != nil && s.logger != nil {
			// The probe cannot confirm the base is intact: fail closed with
			// the same refusal as a recorded prune event. The error stays
			// out of the outcome labels (no new cardinality); the refusal
			// routes through the reindex watermark path so the next
			// selection forces the full re-parse.
			s.logger.DebugContext(ctx, "delta union retention probe failed; refusing closed",
				log.ScopeID(request.scopeID),
				slog.String("generation_id", request.generationID),
				slog.Any("probe_error", err))
		}
		resolved[request.scopeID] = deltaBaseResolution{
			refused:  deltaBaseMissing(request.scopeID, request.generationID, request.commits),
			probeErr: err,
		}
	}
	return resolved, nil
}

// deltaUnionBaseRow is one base lookup row: the trimmed generation id and its
// status.
type deltaUnionBaseRow struct {
	id     string
	status string
}

// readDeltaUnionBases runs deltaUnionBaseQuery for the pairs and returns the
// base row by scope id; a scope with no base is absent. It closes its cursor
// before returning, so the retention probe can run on the same connection.
func (s FactStore) readDeltaUnionBases(ctx context.Context, scopeIDs, commitSHAs []string) (map[string]deltaUnionBaseRow, error) {
	return readDeltaUnionBasesWithQueryer(ctx, s.database, scopeIDs, commitSHAs)
}

func readDeltaUnionBasesWithQueryer(ctx context.Context, queryer db.Queryer, scopeIDs, commitSHAs []string) (map[string]deltaUnionBaseRow, error) {
	rows, err := queryer.QueryContext(ctx, deltaUnionBaseQuery, scopeIDs, commitSHAs)
	if err != nil {
		return nil, fmt.Errorf("resolve delta union base: %w", err)
	}
	defer func() { _ = rows.Close() }()
	bases := make(map[string]deltaUnionBaseRow, len(scopeIDs))
	for rows.Next() {
		var scopeID, baseID, status string
		if scanErr := rows.Scan(&scopeID, &baseID, &status); scanErr != nil {
			return nil, fmt.Errorf("resolve delta union base scan: %w", scanErr)
		}
		bases[scopeID] = deltaUnionBaseRow{id: strings.TrimSpace(baseID), status: status}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve delta union base: %w", err)
	}
	return bases, nil
}

// deltaUnionBasesPruned reports, by scope id, whether retention recorded any
// prune event for each request's resolved base. Only superseded bases are
// probed: active and completed generations are never prune-eligible, so
// probing them would only add a query. An event means the base lost facts to
// retention (wholly or partially) and the union would project short of the
// full tree. A probe failure is returned as an error so the caller can fail
// closed: an unconfirmed base is indistinguishable from a half-pruned one.
func (s FactStore) deltaUnionBasesPruned(
	ctx context.Context,
	superseded []deltaBaseRequest,
	resolved map[string]deltaBaseResolution,
) (map[string]bool, error) {
	scopeHashes := make([]string, 0, len(superseded))
	generationHashes := make([]string, 0, len(superseded))
	scopeByHash := make(map[string]string, len(superseded))
	for _, request := range superseded {
		scopeHash := retentionHashID("scope", request.scopeID)
		scopeHashes = append(scopeHashes, scopeHash)
		generationHashes = append(generationHashes, retentionHashID("generation", resolved[request.scopeID].baseID))
		scopeByHash[scopeHash] = request.scopeID
	}
	return readDeltaUnionBasesPrunedWithQueryer(ctx, s.database, scopeHashes, generationHashes, scopeByHash)
}

func readDeltaUnionBasesPrunedWithQueryer(
	ctx context.Context,
	queryer db.Queryer,
	scopeHashes, generationHashes []string,
	scopeByHash map[string]string,
) (map[string]bool, error) {
	rows, err := queryer.QueryContext(ctx, deltaUnionBasePrunedQuery, scopeHashes, generationHashes)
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

// deltaBaseMissing builds the fail-closed refusal for a delta with no usable
// base: never projected, fully pruned, or retention-pruned while superseded.
func deltaBaseMissing(scopeID, generationID string, commits deltaUnionCommits) *projector.DeltaBaseMissingError {
	return &projector.DeltaBaseMissingError{
		ScopeID:            scopeID,
		GenerationID:       generationID,
		BaselineCommitSHA:  commits.Baseline,
		UnionBaseCommitSHA: commits.UnionBase,
	}
}

const (
	deltaReadReasonNoBaseline      = "no_baseline"
	deltaReadReasonBaseMissing     = "base_missing"
	deltaReadReasonBasePruned      = "base_pruned"
	deltaReadReasonBaseProbeFailed = "base_prune_probe_failed"
	deltaReadReasonScopeMismatch   = "scope_mismatch"
	deltaReadReasonBaseEmpty       = "base_empty"
	deltaReadRepositoryFactQuery   = `SELECT fact_kind, payload FROM fact_records WHERE scope_id = $1 AND generation_id = $2 AND domain_family = 'code' AND fact_kind IN ('repository', 'repositoryFact')`
	deltaReadBaseHasFactsQuery     = `SELECT EXISTS (SELECT 1 FROM fact_records WHERE scope_id = $1 AND generation_id = $2)`
)

// deltaReadChainLink is one generation in a resolved read-surface delta chain
// [F, D1, ..., Dk]. Index 0 is the root full generation (empty touchedPaths);
// indices 1..k are deltas with their normalized touched/deleted paths.
type deltaReadChainLink struct {
	generationID string
	touchedPaths []string
}

// deltaReadBaseResolution captures the single-scope #7797/#8780/v2 delta chain
// resolution outcome for read surfaces (search documents and changed-since).
type deltaReadBaseResolution struct {
	baseGenerationID string
	baseCommit       string
	reason           string
	touchedPaths     []string
	chain            []deltaReadChainLink
	resolved         bool
}

// chainSQLParams converts a resolved delta chain [F, D1, ..., Dk] into the
// parallel SQL arrays (genIDs, ords, touchedOrds, touchedPaths) consumed by
// chain-aware search-document and changed-since SQL queries.
func (r deltaReadBaseResolution) chainSQLParams(targetGenerationID string) (genIDs []string, ords []int32, touchedOrds []int32, touchedPaths []string) {
	if len(r.chain) >= 2 {
		genIDs = make([]string, 0, len(r.chain))
		ords = make([]int32, 0, len(r.chain))
		touchedOrds = []int32{}
		touchedPaths = []string{}
		for i, link := range r.chain {
			genIDs = append(genIDs, link.generationID)
			ords = append(ords, int32(i))
			if i == 0 {
				continue
			}
			for _, p := range link.touchedPaths {
				touchedOrds = append(touchedOrds, int32(i))
				touchedPaths = append(touchedPaths, p)
			}
		}
		return genIDs, ords, touchedOrds, touchedPaths
	}
	genIDs = []string{r.baseGenerationID, targetGenerationID}
	ords = []int32{0, 1}
	touchedOrds = make([]int32, 0, len(r.touchedPaths))
	touchedPaths = make([]string, 0, len(r.touchedPaths))
	for _, p := range r.touchedPaths {
		touchedOrds = append(touchedOrds, 1)
		touchedPaths = append(touchedPaths, p)
	}
	return genIDs, ords, touchedOrds, touchedPaths
}

// resolveDeltaBaseForRead loads one delta generation's baseline/union-base
// commits and incremental flag from scope_generations and resolves its
// non-pruned base full generation (or full incremental chain [F, D1, ..., Dk])
// plus touched/deleted paths from each delta repository fact.
func resolveDeltaBaseForRead(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	requireNonEmptyBase bool,
) (deltaReadBaseResolution, error) {
	rows, err := queryer.QueryContext(ctx, deltaUnionTargetQuery, scopeID, generationID)
	if err != nil {
		return deltaReadBaseResolution{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var (
		isDelta, deltaIncremental            bool
		baseline, unionBase, status, activeG string
	)
	if rows.Next() {
		if scanErr := rows.Scan(&isDelta, &baseline, &unionBase, &deltaIncremental, &status, &activeG); scanErr != nil {
			return deltaReadBaseResolution{}, fmt.Errorf("resolve delta union target scan: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		return deltaReadBaseResolution{}, fmt.Errorf("resolve delta union target: %w", err)
	}
	if !isDelta {
		return deltaReadBaseResolution{}, nil
	}
	return resolveDeltaChainForRead(ctx, queryer, scopeID, generationID, deltaUnionCommitsFor(baseline, unionBase), deltaIncremental, requireNonEmptyBase)
}

// resolveDeltaBaseFromCommits resolves one legacy (non-incremental) delta
// generation's base full generation using the #7797/#8780 base rule.
func resolveDeltaBaseFromCommits(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	commits deltaUnionCommits,
	requireNonEmptyBase bool,
) (deltaReadBaseResolution, error) {
	return resolveDeltaChainForRead(ctx, queryer, scopeID, generationID, commits, false, requireNonEmptyBase)
}

// resolveDeltaChainForRead resolves one delta generation's base full or full
// incremental chain [F, D1, ..., Dk], probing retention for every superseded
// prior link and verifying each delta link's repository fact.
func resolveDeltaChainForRead(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	commits deltaUnionCommits,
	deltaIncremental bool,
	requireNonEmptyBase bool,
) (deltaReadBaseResolution, error) {
	if !deltaIncremental {
		if commits.Baseline == "" {
			return deltaReadBaseResolution{reason: deltaReadReasonNoBaseline}, nil
		}
		bases, err := readDeltaUnionBasesWithQueryer(ctx, queryer, []string{scopeID}, []string{commits.UnionBase})
		if err != nil {
			return deltaReadBaseResolution{}, err
		}
		base := bases[scopeID]
		if base.id == "" {
			return deltaReadBaseResolution{baseCommit: commits.UnionBase, reason: deltaReadReasonBaseMissing}, nil
		}
		if base.status == "superseded" {
			scopeHash := retentionHashID("scope", scopeID)
			pruned, probeErr := readDeltaUnionBasesPrunedWithQueryer(
				ctx, queryer, []string{scopeHash}, []string{retentionHashID("generation", base.id)}, map[string]string{scopeHash: scopeID},
			)
			if probeErr != nil {
				return deltaReadBaseResolution{baseGenerationID: base.id, baseCommit: commits.UnionBase, reason: deltaReadReasonBaseProbeFailed}, nil
			}
			if pruned[scopeID] {
				return deltaReadBaseResolution{baseGenerationID: base.id, baseCommit: commits.UnionBase, reason: deltaReadReasonBasePruned}, nil
			}
		}
		deltaScope, err := readDeltaRepositoryScopeForRead(ctx, queryer, scopeID, generationID)
		if err != nil {
			return deltaReadBaseResolution{}, err
		}
		if !deltaScope.IsDelta {
			return deltaReadBaseResolution{baseGenerationID: base.id, baseCommit: commits.UnionBase, reason: deltaReadReasonScopeMismatch}, nil
		}
		if requireNonEmptyBase {
			hasFacts, err := deltaBaseHasFactsForRead(ctx, queryer, scopeID, base.id)
			if err != nil {
				return deltaReadBaseResolution{}, err
			}
			if !hasFacts {
				return deltaReadBaseResolution{baseGenerationID: base.id, baseCommit: commits.UnionBase, reason: deltaReadReasonBaseEmpty}, nil
			}
		}
		touched := deltaScopeTouchedPaths(deltaScope)
		return deltaReadBaseResolution{
			baseGenerationID: base.id,
			baseCommit:       commits.UnionBase,
			touchedPaths:     touched,
			chain: []deltaReadChainLink{
				{generationID: base.id},
				{generationID: generationID, touchedPaths: touched},
			},
			resolved: true,
		}, nil
	}

	links, err := readDeltaChainLinks(ctx, queryer, scopeID, generationID)
	if err != nil {
		return deltaReadBaseResolution{}, err
	}
	if !validResolvedDeltaChain(links, generationID, commits) {
		return deltaReadBaseResolution{baseCommit: commits.UnionBase, reason: deltaReadReasonBaseMissing}, nil
	}
	baseID := links[0].generationID
	pruned, probeErr := probeSupersededChainLinks(ctx, queryer, scopeID, links[:len(links)-1])
	if probeErr != nil {
		return deltaReadBaseResolution{baseGenerationID: baseID, baseCommit: commits.UnionBase, reason: deltaReadReasonBaseProbeFailed}, nil
	}
	if pruned {
		return deltaReadBaseResolution{baseGenerationID: baseID, baseCommit: commits.UnionBase, reason: deltaReadReasonBasePruned}, nil
	}
	chainLinks := make([]deltaReadChainLink, 0, len(links))
	chainLinks = append(chainLinks, deltaReadChainLink{generationID: baseID})
	var lastTouched []string
	for _, link := range links[1:] {
		deltaScope, err := readDeltaRepositoryScopeForRead(ctx, queryer, scopeID, link.generationID)
		if err != nil {
			return deltaReadBaseResolution{}, err
		}
		if !deltaScope.IsDelta {
			return deltaReadBaseResolution{baseGenerationID: baseID, baseCommit: commits.UnionBase, reason: deltaReadReasonScopeMismatch}, nil
		}
		touched := deltaScopeTouchedPaths(deltaScope)
		lastTouched = touched
		chainLinks = append(chainLinks, deltaReadChainLink{generationID: link.generationID, touchedPaths: touched})
	}
	if requireNonEmptyBase {
		for _, prior := range links[:len(links)-1] {
			hasFacts, err := deltaBaseHasFactsForRead(ctx, queryer, scopeID, prior.generationID)
			if err != nil {
				return deltaReadBaseResolution{}, err
			}
			if !hasFacts {
				return deltaReadBaseResolution{baseGenerationID: baseID, baseCommit: commits.UnionBase, reason: deltaReadReasonBaseEmpty}, nil
			}
		}
	}
	return deltaReadBaseResolution{
		baseGenerationID: baseID,
		baseCommit:       commits.UnionBase,
		touchedPaths:     lastTouched,
		chain:            chainLinks,
		resolved:         true,
	}, nil
}

func readDeltaRepositoryScopeForRead(ctx context.Context, queryer db.Queryer, scopeID, generationID string) (facts.DeltaScope, error) {
	rows, err := queryer.QueryContext(ctx, deltaReadRepositoryFactQuery, scopeID, generationID)
	if err != nil {
		return facts.DeltaScope{}, fmt.Errorf("read delta repository fact: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var envelopes []facts.Envelope
	for rows.Next() {
		var kind string
		var rawPayload []byte
		if err := rows.Scan(&kind, &rawPayload); err != nil {
			return facts.DeltaScope{}, fmt.Errorf("scan delta repository fact: %w", err)
		}
		var payload map[string]any
		if len(rawPayload) > 0 {
			if err := json.Unmarshal(rawPayload, &payload); err != nil {
				return facts.DeltaScope{}, fmt.Errorf("decode delta repository fact payload: %w", err)
			}
		}
		envelopes = append(envelopes, facts.Envelope{FactKind: kind, Payload: payload})
	}
	if err := rows.Err(); err != nil {
		return facts.DeltaScope{}, fmt.Errorf("iterate delta repository fact: %w", err)
	}
	return facts.ParseDeltaScope(envelopes), nil
}

func deltaBaseHasFactsForRead(ctx context.Context, queryer db.Queryer, scopeID, baseGenerationID string) (bool, error) {
	rows, err := queryer.QueryContext(ctx, deltaReadBaseHasFactsQuery, scopeID, baseGenerationID)
	if err != nil {
		return false, fmt.Errorf("check delta base facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var exists bool
	if rows.Next() {
		if err := rows.Scan(&exists); err != nil {
			return false, fmt.Errorf("scan delta base facts: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("iterate delta base facts: %w", err)
	}
	return exists, nil
}

func deltaScopeTouchedPaths(scope facts.DeltaScope) []string {
	touched := make([]string, 0, len(scope.Changed)+len(scope.Deleted))
	prefix := ""
	if scope.RepoPath != "" {
		prefix = scope.RepoPath + "/"
	}
	for _, group := range [][]string{scope.Changed, scope.Deleted} {
		for _, p := range group {
			if p == "" {
				continue
			}
			touched = append(touched, p)
			if prefix != "" {
				if rel, ok := strings.CutPrefix(p, prefix); ok && rel != "" {
					touched = append(touched, rel)
				}
			}
		}
	}
	slices.Sort(touched)
	return slices.Compact(touched)
}

// deltaNormalizedPathPrefixSQL and deltaNormalizedPathSuffixSQL wrap a raw
// SQL text expression to clean stored repository/document paths consistently
// with Go's path.Clean: trimming whitespace, collapsing repeated slashes,
// stripping internal "/." segments, and removing repeated leading "./" prefixes.
const (
	deltaNormalizedPathPrefixSQL = `COALESCE(NULLIF(regexp_replace(regexp_replace(regexp_replace(TRIM(`
	deltaNormalizedPathSuffixSQL = `), '/+', '/', 'g'), '/\.(?=/|$)', '', 'g'), '^(?:\./)+', ''), ''), '')`
)

func deltaNormalizedPathSQL(rawExpr string) string {
	return fmt.Sprintf("%s%s%s", deltaNormalizedPathPrefixSQL, rawExpr, deltaNormalizedPathSuffixSQL)
}
