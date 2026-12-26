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

// UnfencedAnchorQuery resolves the newest prior activated full generation for
// an unfenced incremental filesystem delta (where both baseline and union_base
// commit SHAs are empty).
const UnfencedAnchorQuery = `
SELECT generation_id, status
FROM scope_generations
WHERE scope_id = $1
  AND is_delta = false
  AND activated_at IS NOT NULL
  AND status IN ('active', 'completed', 'superseded')
ORDER BY activated_at DESC, generation_id DESC
LIMIT 1
`

// AnchorChainFileRowsQuery loads the repository and file rows across an
// incremental anchor chain [F, D1, ..., D(k-1)] so the successor guard can
// compute the exact effective live file set after folding intermediate adds
// and deletions.
const AnchorChainFileRowsQuery = `
SELECT generation_id, fact_kind, stable_fact_key, is_tombstone, payload
FROM fact_records
WHERE scope_id = $1
  AND generation_id = ANY($2::text[])
  AND domain_family = 'code'
  AND fact_kind IN ('file', 'fileFact', 'repository', 'repositoryFact')
ORDER BY generation_id, fact_id
`

// ResolveUnfencedAnchor returns the newest prior activated full generation for
// an unfenced incremental delta, probing retention when that full generation is
// superseded. Fails closed with *projector.DeltaBaseMissingError if no prior
// activated full exists, was pruned, or cannot be confirmed intact.
func ResolveUnfencedAnchor(
	ctx context.Context,
	queryer db.Queryer,
	scopeID, generationID string,
) (string, error) {
	rows, err := queryer.QueryContext(ctx, UnfencedAnchorQuery, scopeID)
	if err != nil {
		return "", fmt.Errorf("resolve unfenced delta anchor: %w", err)
	}
	var anchorID, status string
	found := false
	if rows.Next() {
		found = true
		if scanErr := rows.Scan(&anchorID, &status); scanErr != nil {
			_ = rows.Close()
			return "", fmt.Errorf("resolve unfenced delta anchor scan: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return "", fmt.Errorf("resolve unfenced delta anchor: %w", err)
	}
	_ = rows.Close()
	anchorID = strings.TrimSpace(anchorID)
	if !found || anchorID == "" {
		return "", BaseMissing(scopeID, generationID, Commits{})
	}
	if status == "superseded" {
		scopeHash := RetentionHashID("scope", scopeID)
		pruned, probeErr := ReadBasesPruned(
			ctx, queryer,
			[]string{scopeHash},
			[]string{RetentionHashID("generation", anchorID)},
			map[string]string{scopeHash: scopeID},
		)
		if probeErr != nil || pruned[scopeID] {
			return "", BaseMissing(scopeID, generationID, Commits{})
		}
	}
	return anchorID, nil
}

// EffectiveLiveFilePaths loads and folds the chronological anchor chain
// [F, D1, ..., D(k-1)] via facts.OverlayDeltaBase and returns the sorted,
// deduplicated normalized relative paths of all effective live files. Both
// input.AnchorFiles and touched-path counting in the destructive-successor
// guard operate over this exact set so intermediate delta additions and
// deletions are accounted for consistently.
func EffectiveLiveFilePaths(
	ctx context.Context,
	queryer db.Queryer,
	scopeID string,
	anchorIDs []string,
) ([]string, error) {
	if len(anchorIDs) == 0 {
		return []string{}, nil
	}
	rows, err := queryer.QueryContext(ctx, AnchorChainFileRowsQuery, scopeID, anchorIDs)
	if err != nil {
		return nil, fmt.Errorf("read delta successor anchor chain file rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	byGen := make(map[string][]facts.Envelope, len(anchorIDs))
	for rows.Next() {
		var (
			genID, kind, stableKey string
			isTombstone            bool
			rawPayload             []byte
		)
		if scanErr := rows.Scan(&genID, &kind, &stableKey, &isTombstone, &rawPayload); scanErr != nil {
			return nil, fmt.Errorf("scan delta successor anchor chain file row: %w", scanErr)
		}
		var payload map[string]any
		if len(rawPayload) > 0 {
			if err := json.Unmarshal(rawPayload, &payload); err != nil {
				return nil, fmt.Errorf("decode delta successor anchor chain file row payload: %w", err)
			}
		}
		genID = strings.TrimSpace(genID)
		byGen[genID] = append(byGen[genID], facts.Envelope{
			ScopeID:       scopeID,
			GenerationID:  genID,
			FactKind:      kind,
			StableFactKey: stableKey,
			IsTombstone:   isTombstone,
			Payload:       payload,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate delta successor anchor chain file rows: %w", err)
	}
	return FoldEffectiveLiveFilePaths(anchorIDs, byGen), nil
}

// FoldEffectiveLiveFilePaths computes the sorted, deduplicated normalized live
// file paths across chronological generations [F, D1, ..., D(k-1)].
func FoldEffectiveLiveFilePaths(anchorIDs []string, byGen map[string][]facts.Envelope) []string {
	if len(anchorIDs) == 0 {
		return []string{}
	}
	effective := filterLiveFileEnvelopes(byGen[anchorIDs[0]])
	for _, genID := range anchorIDs[1:] {
		layer := byGen[genID]
		deltaScope := facts.ParseDeltaScope(layer)
		if !deltaScope.IsDelta {
			effective = append(effective, filterLiveFileEnvelopes(layer)...)
			continue
		}
		effective = filterLiveFileEnvelopes(facts.OverlayDeltaBase(effective, layer, deltaScope))
	}
	bare := facts.DeltaScope{}
	paths := make([]string, 0, len(effective))
	for _, env := range effective {
		if normalized := bare.FilePath(env); normalized != "" {
			paths = append(paths, normalized)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

func filterLiveFileEnvelopes(rows []facts.Envelope) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(rows))
	for _, env := range rows {
		if env.IsTombstone {
			continue
		}
		if _, ok := facts.FileFactRelativePath(env); ok {
			out = append(out, env)
		}
	}
	return out
}

// CountAnchorFilesTouched counts how many of a single full anchor's file rows
// lie inside touchedOrLive, qualified through deltaScope.
func CountAnchorFilesTouched(
	ctx context.Context,
	querier db.Queryer,
	query string,
	scopeID, anchorID string,
	deltaScope facts.DeltaScope,
	touchedOrLive map[string]struct{},
) (int, error) {
	rows, err := querier.QueryContext(ctx, query, scopeID, anchorID)
	if err != nil {
		return 0, fmt.Errorf("read delta successor anchor file paths: %w", err)
	}
	defer func() { _ = rows.Close() }()
	touched := 0
	for rows.Next() {
		var rel string
		if err := rows.Scan(&rel); err != nil {
			return 0, fmt.Errorf("read delta successor anchor file paths scan: %w", err)
		}
		qualified := deltaScope.FilePath(facts.Envelope{FactKind: "file", Payload: map[string]any{"relative_path": rel}})
		if _, ok := touchedOrLive[qualified]; ok && qualified != "" {
			touched++
		}
	}
	return touched, rows.Err()
}

// CountEffectivePathsTouched counts how many effective live anchor paths
// intersect touchedOrLive after qualifying each path through deltaScope.
func CountEffectivePathsTouched(
	effectivePaths []string,
	deltaScope facts.DeltaScope,
	touchedOrLive map[string]struct{},
) int {
	touched := 0
	for _, rel := range effectivePaths {
		qualified := deltaScope.FilePath(facts.Envelope{
			FactKind: "file",
			Payload:  map[string]any{"relative_path": rel},
		})
		if qualified != "" {
			if _, ok := touchedOrLive[qualified]; ok {
				touched++
			}
		}
	}
	return touched
}
