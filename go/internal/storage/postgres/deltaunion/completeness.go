// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
)

// CapError reports a completeness check past its scope, repository,
// or fact-row cap. AtLeast marks a SQL LIMIT cap+1 sentinel refusal where
// Count is a lower bound rather than an exact total.
type CapError struct {
	Count, Limit int
	Unit         string
	AtLeast      bool
}

// Error renders the narrow-the-filter text for count units past limit.
func (e *CapError) Error() string {
	if e.AtLeast {
		return fmt.Sprintf("delta union completeness covers at least %d %s, past the %d cap: narrow the scope filter", e.Count, e.Unit, e.Limit)
	}
	return fmt.Sprintf("delta union completeness covers %d %s, past the %d cap: narrow the scope filter", e.Count, e.Unit, e.Limit)
}

// ActiveRow is one fact row behind the ACTIVE side.
type ActiveRow struct {
	RepoID           string
	ScopeID          string
	GenerationID     string
	GenerationStatus string
	IsDelta          bool
	Kind             string
	StableKey        string
	Path             string
	Tombstone        bool
	Entity           bool
}

// ChainLink carries one delta generation's touched paths inside a
// chronological incremental chain [D1, ..., Dk].
type ChainLink struct {
	GenerationID string
	Changed      []string
	Deleted      []string
}

// DeltaPaths carries one active delta's touched paths (and optional
// chronological Chain [D1, ..., Dk] for multi-link incremental delta chains).
type DeltaPaths struct {
	BaselineCommit string
	Changed        []string
	Deleted        []string
	Chain          []ChainLink
}

// CompletenessStore reads the independent ACTIVE side for delta-union
// completeness checks without invoking the projector union overlay.
type CompletenessStore struct {
	database db.Queryer
	// Logger, when non-nil, receives incremental delta-chain resolution logs.
	Logger *slog.Logger
}

// NewCompletenessStore builds a CompletenessStore backed by database.
func NewCompletenessStore(database db.Queryer) *CompletenessStore {
	return &CompletenessStore{database: database}
}

const defaultMaxDeltaUnionActiveScopes = 2000

// maxDeltaUnionActiveScopes bounds the active scopes one ReadDeltaUnionActive
// call reads (#12300). The query lists every active scope generation — full
// and delta alike — before callers filter to delta-active scopes, so
// exceeding this bound fails closed with *DeltaUnionCapError
// (unit "scopes", AtLeast true) instead of silently truncating the tail on
// an unfiltered call.
var maxDeltaUnionActiveScopes = defaultMaxDeltaUnionActiveScopes

// deltaUnionActiveGenerationsQuery lists the active generation of every
// in-filter scope (both full-active and delta-active scopes): the generation
// the graph must reflect. For a delta it returns the commit its union base
// resolves at, the #8780 union-base commit COALESCEd to the baseline for a
// legacy delta, the same rule the union read applies. An empty filter covers
// every active scope in scope_generations; LIMIT $3 queries
// maxDeltaUnionActiveScopes+1 rows so ReadDeltaUnionActive fails closed when
// active scopes exceed the cap instead of silently truncating (#12300).
const deltaUnionActiveGenerationsQuery = `
SELECT scope_id, generation_id, is_delta,
       COALESCE(delta_union_base_commit_sha, delta_baseline_commit_sha, ''),
       COALESCE(payload ->> 'delta_incremental', '') = 'true'
FROM scope_generations
WHERE status = 'active'
  AND ($1 OR scope_id = ANY($2))
ORDER BY scope_id
LIMIT $3
`

// deltaUnionActiveBaseQuery resolves, for each delta-active scope, the same
// base the union read resolves: the newest projected full generation at the
// union-base commit (#8780), intact statuses first. It is a deliberate second spelling
// of the union's base rule (deltaUnionBaseQuery), never a call into it, so
// one bug cannot hide in both.
const deltaUnionActiveBaseQuery = `
SELECT DISTINCT ON (a.scope_id)
    a.scope_id, g.generation_id
FROM (SELECT unnest($1::text[]) AS scope_id, unnest($2::text[]) AS baseline) AS a
JOIN scope_generations AS g
  ON g.scope_id = a.scope_id
 AND g.is_delta = false
 AND g.activated_at IS NOT NULL
 AND g.status IN ('active', 'completed', 'superseded')
 AND g.source_commit_sha = a.baseline
ORDER BY a.scope_id, (g.status IN ('active', 'completed')) DESC, g.ingested_at DESC, g.generation_id DESC
`

// maxDeltaUnionActiveFactRows bounds the total fact rows one
// ReadDeltaUnionActive call accumulates in memory (#11734). It is a
// memory-derived safety cap, not a production percentile, and it is NOT
// sized to cover every call the route admits. The only local scale anchor
// is illustrative batch arithmetic, not a measured generation size:
// facts/store/store.go notes 91k facts as ~184 batches of 500 round trips. At that
// illustrative scale one delta-active scope's wanted set (its active
// generation plus its union base; bases are added only for isDelta
// scopes below) is ~182k rows, while a full-active scope contributes its
// single generation (~91k). The route admits up to 500 scopes per check
// (defaultDeltaUnionMaxScopes in apilib/admin), and the unfiltered
// golden-gate caller is bounded by maxDeltaUnionActiveScopes (2000) above,
// so this cap is what bounds total fact rows on both paths: at the
// illustrative scale 500000/182000 = 2.75, so two large delta-active
// scopes pass and the third in one call fails closed with the fact-rows
// cap error ("narrow the scope filter"); the caller re-checks in
// narrower slices. That fail-closed refusal is the intended trade for
// bounded memory: past the cap the read returns the error instead of
// growing process heap without bound (pod OOM) or silently returning a
// truncated snapshot.
var maxDeltaUnionActiveFactRows = 500_000

// deltaUnionActiveFactsQuery reads every fact of the wanted generations with
// the per-row file attribution the assembly needs. Tombstones ride along
// with their flag; the assembly excludes them from both sides. The Entity
// flag counts only the entity types the graph readers count: both readers
// count (f)-[:CONTAINS]->(e:Function) nodes, and the projection writes only
// function/Function content_entity rows as :Function nodes under the file
// (Module, Parameter, and Variable skip the generic phase-E entity write),
// so flagging every content_entity row would read correct graphs as Drifted.
// Both payload casings ride along: collectors emit function and Function.
// The LIMIT is the #11734 in-SQL bound at maxDeltaUnionActiveFactRows+1: the
// extra row proves the caller asked past the cap, and no ORDER BY keeps
// Postgres from sorting the whole wanted set before the bound applies.
const deltaUnionActiveFactsQuery = `
SELECT fr.scope_id,
       NULLIF(fr.payload ->> 'repo_id', ''),
       fr.generation_id,
       g.status,
       g.is_delta,
       fr.fact_kind,
       fr.stable_fact_key,
       CASE WHEN fr.fact_kind IN ('file', 'content_entity', 'parsed_file_data') THEN COALESCE(fr.payload ->> 'relative_path', '')
            WHEN fr.fact_kind = 'content' THEN COALESCE(fr.payload ->> 'content_path', '')
            ELSE '' END,
       fr.is_tombstone,
       (fr.fact_kind = 'content_entity' AND COALESCE(fr.payload ->> 'entity_type', '') IN ('function', 'Function'))
FROM (SELECT unnest($1::text[]) AS scope_id, unnest($2::text[]) AS generation_id) AS wanted
JOIN scope_generations AS g USING (scope_id, generation_id)
JOIN fact_records AS fr USING (scope_id, generation_id)
LIMIT $3
`

// deltaUnionActiveDeltaRepoQuery reads the active deltas' repository facts,
// the independent source of their touched paths and baselines.
const deltaUnionActiveDeltaRepoQuery = `
SELECT fr.scope_id,
       fr.generation_id,
       fr.payload -> 'delta_relative_paths',
       fr.payload -> 'delta_deleted_relative_paths'
FROM (SELECT unnest($1::text[]) AS scope_id, unnest($2::text[]) AS generation_id) AS wanted
JOIN fact_records AS fr USING (scope_id, generation_id)
WHERE fr.fact_kind = 'repository'
  AND COALESCE(fr.payload ->> 'delta_generation', 'false') = 'true'
`

// ActiveSnapshot is the ACTIVE side of the completeness check:
// the rows and delta paths assembled into per-repo expectations.
type ActiveSnapshot struct {
	// Rows carries one row per fact of every wanted generation.
	Rows []ActiveRow
	// Deltas carries touched paths by scope for active delta generations.
	Deltas map[string]DeltaPaths
}

// deltaUnionActiveGen is one in-filter active generation.
type deltaUnionActiveGen struct {
	scope, generation, baseline string
	isDelta                     bool
	deltaIncremental            bool
}

// readDeltaUnionActiveGenerations loads active scope generations bounded at
// maxDeltaUnionActiveScopes and fails closed with *CapError
// (unit "scopes", AtLeast true) when more than maxDeltaUnionActiveScopes match.
func (s CompletenessStore) readDeltaUnionActiveGenerations(
	ctx context.Context,
	scopeIDs []string,
) ([]deltaUnionActiveGen, error) {
	var actives []deltaUnionActiveGen
	rows, err := s.database.QueryContext(ctx, deltaUnionActiveGenerationsQuery,
		len(scopeIDs) == 0, scopeIDs, maxDeltaUnionActiveScopes+1)
	if err != nil {
		return nil, fmt.Errorf("read delta union active generations: %w", err)
	}
	scannedScopes := 0
	for rows.Next() {
		var gen deltaUnionActiveGen
		if err := rows.Scan(&gen.scope, &gen.generation, &gen.isDelta, &gen.baseline, &gen.deltaIncremental); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read delta union active generations scan: %w", err)
		}
		scannedScopes++
		if scannedScopes > maxDeltaUnionActiveScopes {
			_ = rows.Close()
			return nil, &CapError{
				Count:   maxDeltaUnionActiveScopes + 1,
				Limit:   maxDeltaUnionActiveScopes,
				Unit:    "scopes",
				AtLeast: true,
			}
		}
		actives = append(actives, gen)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("read delta union active generations: %w", err)
	}
	_ = rows.Close()
	return actives, nil
}

// ReadActive reads the ACTIVE side for the check: for every
// in-filter scope, its active generation plus, when the active generation is
// a delta, the union's base full generation at its baseline. An empty filter
// covers every active generation, bounded in SQL at maxDeltaUnionActiveScopes
// (failing closed past it with *CapError, unit "scopes",
// AtLeast true, #12300). It never calls the union overlay: the SQL re-derives
// the expected set independently. The facts read is bounded in SQL at
// maxDeltaUnionActiveFactRows; a wanted set past it fails closed with
// *CapError (unit "fact rows", AtLeast true) and no
// snapshot, so callers narrow the scope filter instead of truncating (#11734).
func (s CompletenessStore) ReadActive(
	ctx context.Context,
	scopeIDs []string,
) (ActiveSnapshot, error) {
	if s.database == nil {
		return ActiveSnapshot{}, fmt.Errorf("delta union completeness store database is required")
	}
	snapshot := ActiveSnapshot{Deltas: make(map[string]DeltaPaths)}
	actives, err := s.readDeltaUnionActiveGenerations(ctx, scopeIDs)
	if err != nil {
		return ActiveSnapshot{}, err
	}
	if len(actives) == 0 {
		return snapshot, nil
	}
	wantedScopes := make([]string, 0, len(actives))
	wantedGens := make([]string, 0, len(actives))
	var (
		legacyDeltaScopes    []string
		legacyDeltaBaselines []string
		incrementalReqs      []deltachain.BatchRequest
		incrementalChains    = make(map[string][]deltachain.Link)
		repoQueryScopes      []string
		repoQueryGens        []string
	)
	for _, gen := range actives {
		wantedScopes = append(wantedScopes, gen.scope)
		wantedGens = append(wantedGens, gen.generation)
		if !gen.isDelta {
			continue
		}
		if gen.deltaIncremental {
			incrementalReqs = append(incrementalReqs, deltachain.BatchRequest{
				ScopeID:      gen.scope,
				GenerationID: gen.generation,
				Commits:      deltachain.CommitsFor(gen.baseline, gen.baseline),
			})
			continue
		}
		if strings.TrimSpace(gen.baseline) != "" {
			legacyDeltaScopes = append(legacyDeltaScopes, gen.scope)
			legacyDeltaBaselines = append(legacyDeltaBaselines, strings.TrimSpace(gen.baseline))
			repoQueryScopes = append(repoQueryScopes, gen.scope)
			repoQueryGens = append(repoQueryGens, gen.generation)
		}
	}
	if len(incrementalReqs) != 0 {
		resolved, err := deltachain.ResolveBatch(ctx, s.database, s.Logger, incrementalReqs)
		if err != nil {
			return ActiveSnapshot{}, fmt.Errorf("read delta union incremental chains: %w", err)
		}
		for _, req := range incrementalReqs {
			res := resolved[req.ScopeID]
			if res.Refused != nil || len(res.Chain) < 2 {
				continue
			}
			incrementalChains[req.ScopeID] = res.Chain
			for _, prior := range res.Chain[:len(res.Chain)-1] {
				wantedScopes = append(wantedScopes, req.ScopeID)
				wantedGens = append(wantedGens, prior.GenerationID)
			}
			for _, deltaLink := range res.Chain[1:] {
				repoQueryScopes = append(repoQueryScopes, req.ScopeID)
				repoQueryGens = append(repoQueryGens, deltaLink.GenerationID)
			}
		}
	}
	if len(legacyDeltaScopes) != 0 {
		baseRows, err := s.database.QueryContext(ctx, deltaUnionActiveBaseQuery, legacyDeltaScopes, legacyDeltaBaselines)
		if err != nil {
			return ActiveSnapshot{}, fmt.Errorf("read delta union base generations: %w", err)
		}
		for baseRows.Next() {
			var scope, generation string
			if err := baseRows.Scan(&scope, &generation); err != nil {
				_ = baseRows.Close()
				return ActiveSnapshot{}, fmt.Errorf("read delta union base generations scan: %w", err)
			}
			wantedScopes = append(wantedScopes, scope)
			wantedGens = append(wantedGens, generation)
		}
		if err := baseRows.Err(); err != nil {
			_ = baseRows.Close()
			return ActiveSnapshot{}, fmt.Errorf("read delta union base generations: %w", err)
		}
		_ = baseRows.Close()
	}
	rows, err := s.readDeltaUnionActiveFactRows(ctx, wantedScopes, wantedGens)
	if err != nil {
		return ActiveSnapshot{}, err
	}
	snapshot.Rows = rows
	if len(repoQueryScopes) != 0 {
		if err := s.populateDeltaUnionActivePaths(ctx, actives, legacyDeltaScopes, incrementalChains, repoQueryScopes, repoQueryGens, snapshot.Deltas); err != nil {
			return ActiveSnapshot{}, err
		}
	}
	return snapshot, nil
}

func (s CompletenessStore) readDeltaUnionActiveFactRows(
	ctx context.Context,
	wantedScopes, wantedGens []string,
) ([]ActiveRow, error) {
	factRows, err := s.database.QueryContext(ctx, deltaUnionActiveFactsQuery,
		wantedScopes, wantedGens, maxDeltaUnionActiveFactRows+1)
	if err != nil {
		return nil, fmt.Errorf("read delta union facts: %w", err)
	}
	defer func() { _ = factRows.Close() }()
	// Count every returned row, including the empty-repo rows dropped below:
	// each was read into process memory, so each is part of the #11734 bound.
	var out []ActiveRow
	scanned := 0
	for factRows.Next() {
		var (
			row    ActiveRow
			repoID *string
		)
		if err := factRows.Scan(&row.ScopeID, &repoID, &row.GenerationID, &row.GenerationStatus,
			&row.IsDelta, &row.Kind, &row.StableKey, &row.Path, &row.Tombstone, &row.Entity); err != nil {
			return nil, fmt.Errorf("read delta union facts scan: %w", err)
		}
		scanned++
		if scanned > maxDeltaUnionActiveFactRows {
			return nil, &CapError{
				Count:   maxDeltaUnionActiveFactRows + 1,
				Limit:   maxDeltaUnionActiveFactRows,
				Unit:    "fact rows",
				AtLeast: true,
			}
		}
		if repoID == nil || strings.TrimSpace(*repoID) == "" {
			continue
		}
		row.RepoID = strings.TrimSpace(*repoID)
		out = append(out, row)
	}
	if err := factRows.Err(); err != nil {
		return nil, fmt.Errorf("read delta union facts: %w", err)
	}
	return out, nil
}

func (s CompletenessStore) populateDeltaUnionActivePaths(
	ctx context.Context,
	actives []deltaUnionActiveGen,
	legacyDeltaScopes []string,
	incrementalChains map[string][]deltachain.Link,
	repoQueryScopes, repoQueryGens []string,
	out map[string]DeltaPaths,
) error {
	byScope := make(map[string]deltaUnionActiveGen, len(actives))
	for _, gen := range actives {
		byScope[gen.scope] = gen
	}
	repoRows, err := s.database.QueryContext(ctx, deltaUnionActiveDeltaRepoQuery, repoQueryScopes, repoQueryGens)
	if err != nil {
		return fmt.Errorf("read delta union delta paths: %w", err)
	}
	defer func() { _ = repoRows.Close() }()
	type scopeGen struct{ scope, gen string }
	pathsByScopeGen := make(map[scopeGen]ChainLink, len(repoQueryScopes))
	for repoRows.Next() {
		var (
			scope      string
			genID      string
			changedRaw []byte
			deletedRaw []byte
		)
		if err := repoRows.Scan(&scope, &genID, &changedRaw, &deletedRaw); err != nil {
			return fmt.Errorf("read delta union delta paths scan: %w", err)
		}
		link := ChainLink{GenerationID: strings.TrimSpace(genID)}
		_ = json.Unmarshal(changedRaw, &link.Changed)
		_ = json.Unmarshal(deletedRaw, &link.Deleted)
		pathsByScopeGen[scopeGen{scope: scope, gen: link.GenerationID}] = link
	}
	if err := repoRows.Err(); err != nil {
		return fmt.Errorf("read delta union delta paths: %w", err)
	}
	for _, scope := range legacyDeltaScopes {
		activeGen := byScope[scope]
		if link, ok := pathsByScopeGen[scopeGen{scope: scope, gen: activeGen.generation}]; ok {
			out[scope] = DeltaPaths{
				BaselineCommit: strings.TrimSpace(activeGen.baseline),
				Changed:        link.Changed,
				Deleted:        link.Deleted,
			}
		}
	}
	for scope, links := range incrementalChains {
		activeGen := byScope[scope]
		deltaLinks := links[1:]
		chainPaths := make([]ChainLink, 0, len(deltaLinks))
		for _, deltaLink := range deltaLinks {
			entry, ok := pathsByScopeGen[scopeGen{scope: scope, gen: deltaLink.GenerationID}]
			if !ok {
				entry = ChainLink{GenerationID: deltaLink.GenerationID}
			}
			chainPaths = append(chainPaths, entry)
		}
		last := chainPaths[len(chainPaths)-1]
		out[scope] = DeltaPaths{
			BaselineCommit: strings.TrimSpace(activeGen.baseline),
			Changed:        last.Changed,
			Deleted:        last.Deleted,
			Chain:          chainPaths,
		}
	}
	return nil
}
