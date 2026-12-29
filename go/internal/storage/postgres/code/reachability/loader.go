// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	codeintel "github.com/eshu-hq/eshu/go/internal/contract/code/intel"
)

const listCodeReachabilityRootsSQL = `
SELECT entity_id, metadata->'dead_code_root_kinds' AS root_kinds,
       metadata->>'class_context' AS class_context, entity_name
FROM content_entities
WHERE repo_id = $1
  AND jsonb_typeof(metadata->'dead_code_root_kinds') = 'array'
  AND jsonb_array_length(metadata->'dead_code_root_kinds') > 0
ORDER BY entity_id ASC
`

// listCodeReachabilityRailsRouteFactsSQL loads the repo-wide Rails route-fact
// snapshot the #5494 route-liveness verdict extension joins against. It reads
// the SAME durable fact_records rows and partial index
// (fact_records_framework_routes_repo_path_idx) internal/query's
// ListFrameworkRoutes already uses for live route-evidence display -- the
// WHERE clause repeats that index's exact predicate (fact_kind='file' AND
// framework_semantics IS NOT NULL AND jsonb_array_length(frameworks)>0) so the
// planner can use it, then adds one residual filter narrowing to files that
// actually carry a "rails" section. This carries no new ordering dependency on
// the shared_projection_intents completion gates the CALLS/INHERITS edge
// loads rely on: a stale or not-yet-materialized HANDLES_ROUTE intent can
// never make this query under-report route evidence, because it reads the
// parser's raw route facts directly rather than the downstream materialized
// edge. Any historical fact_records row for the repo counts (no
// generation/source_run filter): a route observed in an OLDER generation still
// counts as positive route evidence or ambiguity, which only ever biases the
// #5494 join toward KEEP, never toward a wrong downgrade -- and a genuinely
// removed controller action simply has no root row to evaluate in the first
// place (roots come from the current content_entities snapshot).
const listCodeReachabilityRailsRouteFactsSQL = `
SELECT
    entries.entry->>'handler' AS handler,
    coalesce((file.payload->'parsed_file_data'->'framework_semantics'->'rails'->>'has_unmodeled_routes')::boolean, FALSE) AS has_unmodeled_routes
FROM fact_records AS file
LEFT JOIN LATERAL jsonb_array_elements(
    coalesce(file.payload->'parsed_file_data'->'framework_semantics'->'rails'->'route_entries', '[]'::jsonb)
) AS entries(entry) ON TRUE
WHERE file.fact_kind = 'file'
  AND file.payload->>'repo_id' = $1
  AND file.payload->'parsed_file_data'->'framework_semantics' IS NOT NULL
  AND jsonb_array_length(
      coalesce(file.payload->'parsed_file_data'->'framework_semantics'->'frameworks', '[]'::jsonb)
  ) > 0
  AND file.payload->'parsed_file_data'->'framework_semantics'->'rails' IS NOT NULL
`

// listCodeReachabilityRubyClassesSQL loads the repo-wide Ruby class ancestry the
// #5376 controller verdict builder walks: every Ruby class entity's simple name,
// its namespace-qualified name (F3, the registry key), and its declared
// qualified_bases. It loads ALL Ruby classes (including base-less ones) so the
// walk can resolve an intermediate hop to an in-corpus class that itself
// declares no base. qualified_name is NULL for pre-upgrade rows; the reducer
// registry falls back to entity_name (simple-key + F1 floor, lag-safe).
// Index-backed on repo_id/entity_type (evidence-5376-code-root-verdicts.md,
// Q1 = 0.46 ms at 505 classes).
const listCodeReachabilityRubyClassesSQL = `
SELECT entity_name, metadata->>'qualified_name' AS qualified_name,
       metadata->'qualified_bases' AS qualified_bases
FROM content_entities
WHERE repo_id = $1
  AND entity_type = 'Class'
  AND language = 'ruby'
ORDER BY entity_name ASC
`

const listCodeReachabilityEdgesSQL = `
SELECT payload->>'caller_entity_id' AS source_entity_id,
       payload->>'callee_entity_id' AS target_entity_id,
       coalesce(nullif(payload->>'relationship_type', ''), 'CALLS') AS relationship_type,
       coalesce(nullif(payload->>'resolution_method', ''), 'unspecified') AS resolution_method
FROM shared_projection_intents
WHERE scope_id = $1
  AND acceptance_unit_id = $2
  AND source_run_id = $3
  AND generation_id = $4
  AND projection_domain = 'code_calls'
  AND completed_at IS NOT NULL
  AND payload->>'caller_entity_id' <> ''
  AND payload->>'callee_entity_id' <> ''
UNION ALL
SELECT payload->>'child_entity_id' AS source_entity_id,
       payload->>'parent_entity_id' AS target_entity_id,
       coalesce(nullif(payload->>'relationship_type', ''), 'INHERITS') AS relationship_type,
       coalesce(nullif(payload->>'resolution_method', ''), 'unspecified') AS resolution_method
FROM shared_projection_intents
WHERE scope_id = $1
  AND acceptance_unit_id = $2
  AND source_run_id = $3
  AND generation_id = $4
  AND projection_domain = 'inheritance_edges'
  AND completed_at IS NOT NULL
  AND payload->>'child_entity_id' <> ''
  AND payload->>'parent_entity_id' <> ''
ORDER BY source_entity_id ASC, target_entity_id ASC, relationship_type ASC
`

const maxPendingCodeReachabilityPages = 100

type pendingCodeReachabilityCandidate struct {
	scopeID      string
	repositoryID string
	sourceRunID  string
	generationID string
	completedAt  time.Time
	isDelta      bool
}

func (s *CodeReachabilityStore) loadPendingCodeReachabilityCandidatePage(
	ctx context.Context,
	limit int,
	hasCursor bool,
	afterCompletedAt time.Time,
	afterRepositoryID string,
) ([]pendingCodeReachabilityCandidate, error) {
	var (
		query string
		args  []any
	)
	if !hasCursor {
		query = listPendingCodeReachabilityInputsSQL
		args = []any{limit, CodeReachabilityVerdictSchemaEpoch}
	} else {
		query = listPendingCodeReachabilityInputsAfterSQL
		args = []any{limit, CodeReachabilityVerdictSchemaEpoch, afterCompletedAt, afterRepositoryID}
	}
	rows, err := s.database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query pending code reachability inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]pendingCodeReachabilityCandidate, 0, limit)
	for rows.Next() {
		var candidate pendingCodeReachabilityCandidate
		if err := rows.Scan(
			&candidate.scopeID,
			&candidate.repositoryID,
			&candidate.sourceRunID,
			&candidate.generationID,
			&candidate.completedAt,
			&candidate.isDelta,
		); err != nil {
			return nil, fmt.Errorf("scan pending code reachability input: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, nil
}

// LoadPendingCodeReachabilityInputs loads bounded active-generation snapshots
// whose completed traversed code-edge intents are newer than materialized
// reachability. When a page contains refused delta candidates, it paginates
// forward via keyset continuation up to maxPendingCodeReachabilityPages and
// emits a structured warning if the safety cap is exhausted while more
// candidates remain.
func (s *CodeReachabilityStore) LoadPendingCodeReachabilityInputs(
	ctx context.Context,
	limit int,
) ([]codeintel.CodeReachabilityProjectionInput, error) {
	if limit <= 0 {
		limit = 10
	}

	inputs := make([]codeintel.CodeReachabilityProjectionInput, 0, limit)
	var (
		hasCursor         bool
		afterCompletedAt  time.Time
		afterRepositoryID string
		pagesScanned      int
		refusedDeltas     int
		exhausted         bool
	)
	for page := 0; page < maxPendingCodeReachabilityPages && len(inputs) < limit; page++ {
		candidates, err := s.loadPendingCodeReachabilityCandidatePage(
			ctx, limit, hasCursor, afterCompletedAt, afterRepositoryID,
		)
		if err != nil {
			return nil, err
		}
		pagesScanned++
		if len(candidates) == 0 {
			exhausted = true
			break
		}
		last := candidates[len(candidates)-1]
		hasCursor = true
		afterCompletedAt = last.completedAt
		afterRepositoryID = last.repositoryID

		for _, candidate := range candidates {
			if len(inputs) >= limit {
				break
			}
			var edges []codeintel.CodeReachabilityEdge
			if candidate.isDelta {
				var ok bool
				edges, ok, err = s.loadDeltaCodeReachabilityEdges(
					ctx,
					candidate.scopeID,
					candidate.repositoryID,
					candidate.sourceRunID,
					candidate.generationID,
				)
				if err != nil {
					return nil, err
				}
				if !ok {
					refusedDeltas++
					continue
				}
			} else {
				edges, err = s.loadCodeReachabilityEdges(ctx, candidate.scopeID, candidate.repositoryID, candidate.sourceRunID, candidate.generationID)
				if err != nil {
					return nil, err
				}
			}
			roots, err := s.loadCodeReachabilityRoots(ctx, candidate.repositoryID)
			if err != nil {
				return nil, err
			}
			// Only pay for the repo-wide Ruby class-registry load when this
			// repository actually has a controller-action root to evaluate; a
			// non-Ruby or controller-free repository loads no classes.
			var rubyClasses []codeintel.RubyClassEntity
			var rubyRoutes codeintel.RubyRailsRouteFacts
			if codeReachabilityRootsHaveRailsController(roots) {
				rubyClasses, err = s.loadCodeReachabilityRubyClasses(ctx, candidate.repositoryID)
				if err != nil {
					return nil, err
				}
				rubyRoutes, err = s.loadCodeReachabilityRailsRouteFacts(ctx, candidate.repositoryID)
				if err != nil {
					return nil, err
				}
			}
			if candidate.isDelta {
				s.observeDeltaLoad(ctx, DeltaLoadOutcomeLoaded)
			}
			inputs = append(inputs, codeintel.CodeReachabilityProjectionInput{
				ScopeID:      candidate.scopeID,
				GenerationID: candidate.generationID,
				RepositoryID: candidate.repositoryID,
				Roots:        roots,
				Edges:        edges,
				RubyClasses:  rubyClasses,
				RubyRoutes:   rubyRoutes,
				UpdatedAt:    candidate.completedAt,
			})
		}
		if len(candidates) < limit {
			exhausted = true
			break
		}
	}
	if pagesScanned == maxPendingCodeReachabilityPages && len(inputs) < limit && !exhausted && s.Logger != nil {
		s.Logger.WarnContext(
			ctx,
			"code reachability pending scan reached page cap with refused deltas; healthy repositories may be delayed",
			slog.String("event_name", "code_reachability.pending_scan_cap_reached"),
			slog.Int("pages_scanned", pagesScanned),
			slog.Int("refused_deltas", refusedDeltas),
			slog.Int("returned_inputs", len(inputs)),
			slog.Int("limit", limit),
		)
	}
	return inputs, nil
}

// LatestCompletedIntentTime implements the #10870 idle-probe half of
// CodeReachabilityInputLoader: the newest completed_at across the traversed
// code-edge intent domains. ok is false when no completed intent exists in
// either domain. The single-row statement is two index-tip probes (see
// codeReachabilityIntentCursorSQL), O(1) in the number of ready runs.
func (s *CodeReachabilityStore) LatestCompletedIntentTime(
	ctx context.Context,
) (time.Time, bool, error) {
	rows, err := s.database.QueryContext(ctx, codeReachabilityIntentCursorSQL)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("query code reachability intent cursor: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var codeCalls, inheritanceEdges sql.NullTime
	if rows.Next() {
		if err := rows.Scan(&codeCalls, &inheritanceEdges); err != nil {
			return time.Time{}, false, fmt.Errorf("scan code reachability intent cursor: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, err
	}
	latest, ok := codeReachabilityIntentCursorMax(codeCalls, inheritanceEdges)
	if !ok {
		return time.Time{}, false, nil
	}
	return latest, true, nil
}

// codeReachabilityIntentCursorMax folds the two per-domain probe maxima,
// ignoring domains with no completed intent.
func codeReachabilityIntentCursorMax(codeCalls, inheritanceEdges sql.NullTime) (time.Time, bool) {
	latest := time.Time{}
	ok := false
	for _, candidate := range []sql.NullTime{codeCalls, inheritanceEdges} {
		if !candidate.Valid {
			continue
		}
		if !ok || candidate.Time.After(latest) {
			latest, ok = candidate.Time, true
		}
	}
	return latest, ok
}

// codeReachabilityRootsHaveRailsController reports whether any loaded root
// carries the ruby.rails_controller_action kind, gating the repo-wide Ruby
// class-registry load to Ruby repositories with controller roots.
func codeReachabilityRootsHaveRailsController(roots []codeintel.CodeReachabilityRoot) bool {
	for _, root := range roots {
		for _, kind := range root.RootKinds {
			if kind == codeintel.CodeRootKindRubyRailsControllerAction {
				return true
			}
		}
	}
	return false
}

func (s *CodeReachabilityStore) loadCodeReachabilityRoots(
	ctx context.Context,
	repositoryID string,
) ([]codeintel.CodeReachabilityRoot, error) {
	rows, err := s.database.QueryContext(ctx, listCodeReachabilityRootsSQL, repositoryID)
	if err != nil {
		return nil, fmt.Errorf("query code reachability roots: %w", err)
	}
	defer func() { _ = rows.Close() }()

	roots := make([]codeintel.CodeReachabilityRoot, 0)
	for rows.Next() {
		var root codeintel.CodeReachabilityRoot
		var rootKindsRaw []byte
		var classContext sql.NullString
		var actionName sql.NullString
		if err := rows.Scan(&root.EntityID, &rootKindsRaw, &classContext, &actionName); err != nil {
			return nil, fmt.Errorf("scan code reachability root: %w", err)
		}
		if err := json.Unmarshal(rootKindsRaw, &root.RootKinds); err != nil {
			return nil, fmt.Errorf("unmarshal code reachability root kinds: %w", err)
		}
		root.ClassContext = strings.TrimSpace(classContext.String)
		root.ActionName = strings.TrimSpace(actionName.String)
		roots = append(roots, root)
	}
	return roots, rows.Err()
}

// loadCodeReachabilityRailsRouteFacts loads the repo-wide Rails route-fact
// snapshot the #5494 route-liveness verdict extension joins against (see
// listCodeReachabilityRailsRouteFactsSQL). HasAnyRouteEvidence is true
// whenever this query returns at least one row: every returned row comes from
// a file whose "rails" framework_semantics section was observed, whether or
// not that file itself produced a resolvable route_entries handler.
func (s *CodeReachabilityStore) loadCodeReachabilityRailsRouteFacts(
	ctx context.Context,
	repositoryID string,
) (codeintel.RubyRailsRouteFacts, error) {
	rows, err := s.database.QueryContext(ctx, listCodeReachabilityRailsRouteFactsSQL, repositoryID)
	if err != nil {
		return codeintel.RubyRailsRouteFacts{}, fmt.Errorf("query code reachability rails route facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	facts := codeintel.RubyRailsRouteFacts{RoutedHandlers: make(map[string]struct{})}
	for rows.Next() {
		var handler sql.NullString
		var hasUnmodeledRoutes bool
		if err := rows.Scan(&handler, &hasUnmodeledRoutes); err != nil {
			return codeintel.RubyRailsRouteFacts{}, fmt.Errorf("scan code reachability rails route fact: %w", err)
		}
		facts.HasAnyRouteEvidence = true
		if hasUnmodeledRoutes {
			facts.HasUnmodeledRoutes = true
		}
		if trimmed := strings.TrimSpace(handler.String); trimmed != "" {
			facts.RoutedHandlers[trimmed] = struct{}{}
		}
	}
	return facts, rows.Err()
}

// loadCodeReachabilityRubyClasses loads the repo-wide Ruby class ancestry
// (name + declared qualified_bases). A class with no declared superclass carries
// a nil/absent qualified_bases and is still returned so it is a known class the
// verdict walk can resolve an intermediate hop to.
func (s *CodeReachabilityStore) loadCodeReachabilityRubyClasses(
	ctx context.Context,
	repositoryID string,
) ([]codeintel.RubyClassEntity, error) {
	rows, err := s.database.QueryContext(ctx, listCodeReachabilityRubyClassesSQL, repositoryID)
	if err != nil {
		return nil, fmt.Errorf("query code reachability ruby classes: %w", err)
	}
	defer func() { _ = rows.Close() }()

	classes := make([]codeintel.RubyClassEntity, 0)
	for rows.Next() {
		var class codeintel.RubyClassEntity
		var qualifiedName sql.NullString
		var qualifiedBasesRaw []byte
		if err := rows.Scan(&class.Name, &qualifiedName, &qualifiedBasesRaw); err != nil {
			return nil, fmt.Errorf("scan code reachability ruby class: %w", err)
		}
		class.QualifiedName = strings.TrimSpace(qualifiedName.String)
		if len(qualifiedBasesRaw) > 0 {
			if err := json.Unmarshal(qualifiedBasesRaw, &class.QualifiedBases); err != nil {
				return nil, fmt.Errorf("unmarshal code reachability ruby class qualified bases: %w", err)
			}
		}
		classes = append(classes, class)
	}
	return classes, rows.Err()
}

func (s *CodeReachabilityStore) loadCodeReachabilityEdges(
	ctx context.Context,
	scopeID string,
	repositoryID string,
	sourceRunID string,
	generationID string,
) ([]codeintel.CodeReachabilityEdge, error) {
	rows, err := s.database.QueryContext(ctx, listCodeReachabilityEdgesSQL, scopeID, repositoryID, sourceRunID, generationID)
	if err != nil {
		return nil, fmt.Errorf("query code reachability edges: %w", err)
	}
	defer func() { _ = rows.Close() }()

	edges := make([]codeintel.CodeReachabilityEdge, 0)
	for rows.Next() {
		var edge codeintel.CodeReachabilityEdge
		if err := rows.Scan(
			&edge.SourceEntityID,
			&edge.TargetEntityID,
			&edge.RelationshipType,
			&edge.ResolutionMethod,
		); err != nil {
			return nil, fmt.Errorf("scan code reachability edge: %w", err)
		}
		edge.RelationshipType = strings.ToUpper(strings.TrimSpace(edge.RelationshipType))
		edges = append(edges, edge)
	}
	return edges, rows.Err()
}
