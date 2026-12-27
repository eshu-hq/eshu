// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Read-surface delta chain refusal reasons.
const (
	ReasonNoBaseline      = "no_baseline"
	ReasonBaseMissing     = "base_missing"
	ReasonBasePruned      = "base_pruned"
	ReasonBaseProbeFailed = "base_prune_probe_failed"
	ReasonScopeMismatch   = "scope_mismatch"
	ReasonBaseEmpty       = "base_empty"

	readRepositoryFactQuery = `SELECT fact_kind, payload FROM fact_records WHERE scope_id = $1 AND generation_id = $2 AND domain_family = 'code' AND fact_kind IN ('repository', 'repositoryFact')`
	readBaseHasFactsQuery   = `SELECT EXISTS (SELECT 1 FROM fact_records WHERE scope_id = $1 AND generation_id = $2)`
)

// NormalizedPathPrefixSQL and NormalizedPathSuffixSQL wrap a raw SQL text
// expression to clean stored repository/document paths consistently with Go's
// path.Clean: trimming whitespace, collapsing repeated slashes, stripping
// internal "/." segments, and removing repeated leading "./" prefixes.
const (
	NormalizedPathPrefixSQL = `COALESCE(NULLIF(regexp_replace(regexp_replace(regexp_replace(TRIM(`
	NormalizedPathSuffixSQL = `), '/+', '/', 'g'), '/\.(?=/|$)', '', 'g'), '^(?:\./)+', ''), ''), '')`
)

// NormalizedPathSQL wraps rawExpr in the path-normalization SQL expression.
func NormalizedPathSQL(rawExpr string) string {
	return fmt.Sprintf("%s%s%s", NormalizedPathPrefixSQL, rawExpr, NormalizedPathSuffixSQL)
}

// ReadLink is one generation in a resolved read-surface delta chain
// [F, D1, ..., Dk]. Index 0 is the root full generation (empty TouchedPaths);
// indices 1..k are deltas with their normalized touched/deleted paths.
type ReadLink struct {
	GenerationID string
	TouchedPaths []string
}

// ReadResolution captures single-scope #7797/#8780/v2 delta chain resolution
// for read surfaces (search documents and changed-since).
type ReadResolution struct {
	BaseGenerationID string
	BaseCommit       string
	Reason           string
	TouchedPaths     []string
	Chain            []ReadLink
	Resolved         bool
}

// ChainSQLParams converts a resolved delta chain [F, D1, ..., Dk] into the
// parallel SQL arrays (genIDs, ords, touchedOrds, touchedPaths) consumed by
// chain-aware search-document and changed-since SQL queries.
func (r ReadResolution) ChainSQLParams(targetGenerationID string) (genIDs []string, ords []int32, touchedOrds []int32, touchedPaths []string) {
	if len(r.Chain) >= 2 {
		genIDs = make([]string, 0, len(r.Chain))
		ords = make([]int32, 0, len(r.Chain))
		touchedOrds = []int32{}
		touchedPaths = []string{}
		for i, link := range r.Chain {
			genIDs = append(genIDs, link.GenerationID)
			ords = append(ords, int32(i))
			if i == 0 {
				continue
			}
			for _, p := range link.TouchedPaths {
				touchedOrds = append(touchedOrds, int32(i))
				touchedPaths = append(touchedPaths, p)
			}
		}
		return genIDs, ords, touchedOrds, touchedPaths
	}
	genIDs = []string{r.BaseGenerationID, targetGenerationID}
	ords = []int32{0, 1}
	touchedOrds = make([]int32, 0, len(r.TouchedPaths))
	touchedPaths = make([]string, 0, len(r.TouchedPaths))
	for _, p := range r.TouchedPaths {
		touchedOrds = append(touchedOrds, 1)
		touchedPaths = append(touchedPaths, p)
	}
	return genIDs, ords, touchedOrds, touchedPaths
}

// ResolveForRead loads one delta generation's commits and incremental flag
// from scope_generations and resolves its non-pruned base or full chain
// [F, D1, ..., Dk] plus touched/deleted paths from each delta repository fact.
func ResolveForRead(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	requireNonEmptyBase bool,
) (ReadResolution, error) {
	target, err := ReadTarget(ctx, queryer, scopeID, generationID)
	if err != nil {
		return ReadResolution{}, err
	}
	if !target.IsDelta {
		return ReadResolution{}, nil
	}
	return ResolveChainForRead(ctx, queryer, scopeID, generationID, target.Commits, target.DeltaIncremental, requireNonEmptyBase)
}

// ResolveChainForRead resolves one delta generation's base full or full
// incremental chain [F, D1, ..., Dk], probing retention for every superseded
// prior link and verifying each delta link's repository fact.
func ResolveChainForRead(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	commits Commits,
	deltaIncremental bool,
	requireNonEmptyBase bool,
) (ReadResolution, error) {
	if !deltaIncremental {
		return resolveLegacyForRead(ctx, queryer, scopeID, generationID, commits, requireNonEmptyBase)
	}
	links, err := ReadLinks(ctx, queryer, scopeID, generationID)
	if err != nil {
		return ReadResolution{}, err
	}
	if !Valid(links, generationID, commits) {
		return ReadResolution{BaseCommit: commits.UnionBase, Reason: ReasonBaseMissing}, nil
	}
	baseID := links[0].GenerationID
	pruned, probeErr := ProbeSupersededLinks(ctx, queryer, scopeID, links[:len(links)-1])
	if probeErr != nil {
		return ReadResolution{BaseGenerationID: baseID, BaseCommit: commits.UnionBase, Reason: ReasonBaseProbeFailed}, nil
	}
	if pruned {
		return ReadResolution{BaseGenerationID: baseID, BaseCommit: commits.UnionBase, Reason: ReasonBasePruned}, nil
	}
	chainLinks := make([]ReadLink, 0, len(links))
	chainLinks = append(chainLinks, ReadLink{GenerationID: baseID})
	var lastTouched []string
	for _, link := range links[1:] {
		deltaScope, err := ReadRepositoryScope(ctx, queryer, scopeID, link.GenerationID)
		if err != nil {
			return ReadResolution{}, err
		}
		if !deltaScope.IsDelta {
			return ReadResolution{BaseGenerationID: baseID, BaseCommit: commits.UnionBase, Reason: ReasonScopeMismatch}, nil
		}
		touched := ScopeTouchedPaths(deltaScope)
		lastTouched = touched
		chainLinks = append(chainLinks, ReadLink{GenerationID: link.GenerationID, TouchedPaths: touched})
	}
	if requireNonEmptyBase {
		for _, prior := range links[:len(links)-1] {
			hasFacts, err := BaseHasFacts(ctx, queryer, scopeID, prior.GenerationID)
			if err != nil {
				return ReadResolution{}, err
			}
			if !hasFacts {
				return ReadResolution{BaseGenerationID: baseID, BaseCommit: commits.UnionBase, Reason: ReasonBaseEmpty}, nil
			}
		}
	}
	return ReadResolution{
		BaseGenerationID: baseID,
		BaseCommit:       commits.UnionBase,
		TouchedPaths:     lastTouched,
		Chain:            chainLinks,
		Resolved:         true,
	}, nil
}

func resolveLegacyForRead(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
	commits Commits,
	requireNonEmptyBase bool,
) (ReadResolution, error) {
	if commits.Baseline == "" {
		return ReadResolution{Reason: ReasonNoBaseline}, nil
	}
	bases, err := ReadBases(ctx, queryer, []string{scopeID}, []string{commits.UnionBase})
	if err != nil {
		return ReadResolution{}, err
	}
	base := bases[scopeID]
	if base.ID == "" {
		return ReadResolution{BaseCommit: commits.UnionBase, Reason: ReasonBaseMissing}, nil
	}
	if base.Status == "superseded" {
		scopeHash := RetentionHashID("scope", scopeID)
		pruned, probeErr := ReadBasesPruned(
			ctx, queryer, []string{scopeHash}, []string{RetentionHashID("generation", base.ID)}, map[string]string{scopeHash: scopeID},
		)
		if probeErr != nil {
			return ReadResolution{BaseGenerationID: base.ID, BaseCommit: commits.UnionBase, Reason: ReasonBaseProbeFailed}, nil
		}
		if pruned[scopeID] {
			return ReadResolution{BaseGenerationID: base.ID, BaseCommit: commits.UnionBase, Reason: ReasonBasePruned}, nil
		}
	}
	deltaScope, err := ReadRepositoryScope(ctx, queryer, scopeID, generationID)
	if err != nil {
		return ReadResolution{}, err
	}
	if !deltaScope.IsDelta {
		return ReadResolution{BaseGenerationID: base.ID, BaseCommit: commits.UnionBase, Reason: ReasonScopeMismatch}, nil
	}
	if requireNonEmptyBase {
		hasFacts, err := BaseHasFacts(ctx, queryer, scopeID, base.ID)
		if err != nil {
			return ReadResolution{}, err
		}
		if !hasFacts {
			return ReadResolution{BaseGenerationID: base.ID, BaseCommit: commits.UnionBase, Reason: ReasonBaseEmpty}, nil
		}
	}
	touched := ScopeTouchedPaths(deltaScope)
	return ReadResolution{
		BaseGenerationID: base.ID,
		BaseCommit:       commits.UnionBase,
		TouchedPaths:     touched,
		Chain: []ReadLink{
			{GenerationID: base.ID},
			{GenerationID: generationID, TouchedPaths: touched},
		},
		Resolved: true,
	}, nil
}

// ReadRepositoryScope reads and parses the delta repository fact for one
// (scope_id, generation_id).
func ReadRepositoryScope(ctx context.Context, queryer db.Queryer, scopeID, generationID string) (facts.DeltaScope, error) {
	rows, err := queryer.QueryContext(ctx, readRepositoryFactQuery, scopeID, generationID)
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

// BaseHasFacts checks whether baseGenerationID still holds at least one fact
// row for scopeID.
func BaseHasFacts(ctx context.Context, queryer db.Queryer, scopeID, baseGenerationID string) (bool, error) {
	rows, err := queryer.QueryContext(ctx, readBaseHasFactsQuery, scopeID, baseGenerationID)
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

// ScopeTouchedPaths returns the sorted, deduplicated touched/deleted paths
// (both repo-qualified and relative) for SQL path matching.
func ScopeTouchedPaths(scope facts.DeltaScope) []string {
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
