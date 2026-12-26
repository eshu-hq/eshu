// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ProjectionFacts is one claimed generation's projection input as the fact
// store loaded it. For a delta generation projected over its #7797 delta-base
// union, UnionBaseGenerationID names the root base full generation the overlay
// was built from, UnionBaseGenerationIDs lists all prior chain links
// [F, D1, ..., D(k-1)], and UnionOutcome records how the read resolved. For a
// pending delta taking the O(changed) fast path, FastPath is true,
// UnionOutcome is DeltaUnionFastPath, and UnionBaseGenerationID is empty.
type ProjectionFacts struct {
	// Facts is the projection input in (observed_at, fact_id) order.
	Facts []facts.Envelope
	// UnionBaseGenerationID names the root union base full generation, or is
	// empty when the load read one generation (full, legacy, or fast path).
	UnionBaseGenerationID string
	// UnionBaseGenerationIDs lists every prior chain link [F, D1, ..., D(k-1)]
	// whose rows may appear in Facts during a chain union load.
	UnionBaseGenerationIDs []string
	// UnionOutcome is the union or fast-path read's outcome.
	UnionOutcome DeltaUnionOutcome
	// UnionChained reports that the delta was diffed over a prior delta: its
	// fence commit is not its union base's commit (#8780). Diagnostic only.
	UnionChained bool
	// FastPath reports that the load took the O(changed) pending-delta fast
	// path with zero base fact rows loaded.
	FastPath bool
	// ProjectionMode is the closed delta projection mode label
	// (fast_path, union_rebuild, union_cross_file_fallback, or "" for
	// non-delta / legacy single-generation loads).
	ProjectionMode string
}

// ProjectionGeneration returns generation prepared for Project. A fast-path
// load marks the copy as a delta with DeltaUnionBaseGenerationID cleared. A
// union load marks the copy as a delta and names its root union base on
// DeltaUnionBaseGenerationID, the field the fact boundary widens on. Any
// unprojectable union outcome (such as DeltaUnionScopeMismatch) is refused
// here before any write.
func (f ProjectionFacts) ProjectionGeneration(generation scope.ScopeGeneration) (scope.ScopeGeneration, error) {
	base := strings.TrimSpace(f.UnionBaseGenerationID)
	generation.DeltaUnionBaseGenerationID = ""
	generation.DeltaUnionChained = false
	if f.FastPath || f.UnionOutcome == DeltaUnionFastPath {
		if base != "" {
			return scope.ScopeGeneration{}, fmt.Errorf(
				"fast-path delta load for generation %q unexpectedly named union base %q; refusing to project it",
				generation.GenerationID, base)
		}
		generation.IsDelta = true
		generation.DeltaUnionChained = f.UnionChained
		return generation, nil
	}
	if base == "" {
		if f.UnionOutcome == DeltaUnionScopeMismatch {
			return scope.ScopeGeneration{}, fmt.Errorf(
				"delta load for generation %q resolved %q; refusing to project it",
				generation.GenerationID, f.UnionOutcome)
		}
		return generation, nil
	}
	if !f.UnionOutcome.IsProjectableUnion() {
		return scope.ScopeGeneration{}, fmt.Errorf(
			"delta union load for generation %q over base %q resolved %q, not a projectable union outcome; refusing to project it",
			generation.GenerationID, base, f.UnionOutcome)
	}
	generation.IsDelta = true
	generation.DeltaUnionBaseGenerationID = base
	generation.DeltaUnionChained = f.UnionChained
	return generation, nil
}

// WithProjectionContext attaches the delta projection mode and authorized
// prior chain generation IDs to ctx for Runtime.Project.
func (f ProjectionFacts) WithProjectionContext(ctx context.Context) context.Context {
	mode := f.EffectiveProjectionMode()
	if mode == "" && len(f.UnionBaseGenerationIDs) == 0 {
		return ctx
	}
	return runtime.WithDeltaProjectionContext(ctx, runtime.DeltaProjectionContext{
		Mode:              mode,
		BaseGenerationIDs: f.UnionBaseGenerationIDs,
	})
}

// EffectiveProjectionMode returns the closed delta_projection_mode label for
// this load, or "" for non-delta / legacy single-generation loads.
// graphRepositoryPresenceChecker is an optional capability on ProjectionRunner
// used to verify that a fast-path delta's predecessor repository still exists
// in the canonical graph before skipping the base fact union.
type graphRepositoryPresenceChecker interface {
	HasLiveRepository(ctx context.Context, repoID string) (bool, error)
}

// fullUnionFactStore is an optional capability on FactStore that loads the
// full delta chain union (bypassing the fast path) when the graph lacks the
// predecessor repository (for example after a graph wipe or cold rebuild).
type fullUnionFactStore interface {
	LoadProjectionFactsFullUnion(ctx context.Context, work ScopeGenerationWork) (ProjectionFacts, error)
}

// ResolveFastPathGraphFallback reloads work via the full delta chain union
// when loaded used the O(changed) fast path but runner reports that the
// canonical graph does not currently hold the repository (e.g. wiped or cold
// graph). Steady-state live repositories take one indexed PK probe and remain
// on the fast path. Context cancellation returns the probe error directly;
// absent-repository and non-canceled probe-error fallbacks emit structured
// operator logs before reloading the full union.
func ResolveFastPathGraphFallback(
	ctx context.Context,
	work ScopeGenerationWork,
	loaded ProjectionFacts,
	runner ProjectionRunner,
	store FactStore,
	logger *slog.Logger,
) (ProjectionFacts, error) {
	if !loaded.FastPath {
		return loaded, nil
	}
	repoID := strings.TrimSpace(work.Scope.Metadata["repo_id"])
	if repoID == "" {
		return loaded, nil
	}
	checker, ok := runner.(graphRepositoryPresenceChecker)
	if !ok {
		return loaded, nil
	}
	fullStore, ok := store.(fullUnionFactStore)
	if !ok {
		return loaded, nil
	}
	present, err := checker.HasLiveRepository(ctx, repoID)
	if err == nil && present {
		return loaded, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return ProjectionFacts{}, err
		}
		if logger != nil {
			logger.WarnContext(
				ctx,
				"projector delta fast-path graph presence probe failed; falling back to full union",
				slog.String("event_name", "projector.delta_fast_path.graph_probe_fallback"),
				slog.String("scope_id", work.Scope.ScopeID),
				slog.String("generation_id", work.Generation.GenerationID),
				slog.String("repo_id", repoID),
				slog.String("reason", "probe_error"),
				slog.Any("error", err),
			)
		}
	} else if logger != nil {
		logger.InfoContext(
			ctx,
			"projector delta fast-path repository absent from canonical graph; falling back to full union",
			slog.String("event_name", "projector.delta_fast_path.graph_absent_fallback"),
			slog.String("scope_id", work.Scope.ScopeID),
			slog.String("generation_id", work.Generation.GenerationID),
			slog.String("repo_id", repoID),
			slog.String("reason", "repository_absent"),
		)
	}
	return fullStore.LoadProjectionFactsFullUnion(ctx, work)
}

func (f ProjectionFacts) EffectiveProjectionMode() string {
	if f.ProjectionMode != "" {
		return f.ProjectionMode
	}
	if f.FastPath {
		return telemetry.DeltaProjectionModeFastPath
	}
	switch f.UnionOutcome {
	case DeltaUnionFastPath:
		return telemetry.DeltaProjectionModeFastPath
	case DeltaUnionCrossFileFallback:
		return telemetry.DeltaProjectionModeUnionCrossFileFallback
	case DeltaUnionRebuild, DeltaUnionBaseFound:
		return telemetry.DeltaProjectionModeUnionRebuild
	default:
		return ""
	}
}

// RequiresDeltaUnionForCrossFileCanonical reports whether a pending delta's
// changed/deleted paths or emitted entities touch cross-file canonical Helm or
// Flux rules (any changed or deleted YAML file or Helm template) that require
// full-repository union materialization rather than the O(changed) fast path.
func RequiresDeltaUnionForCrossFileCanonical(deltaFacts []facts.Envelope) bool {
	for i := range deltaFacts {
		env := deltaFacts[i]
		kind := strings.TrimSuffix(env.FactKind, "Fact")
		switch kind {
		case "repository":
			for _, raw := range payloadStringList(env.Payload, "delta_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
			for _, raw := range payloadStringList(env.Payload, "delta_deleted_relative_paths") {
				if isCrossFileCanonicalPath(raw) {
					return true
				}
			}
		case "content_entity":
			if entityType, ok := env.Payload["entity_type"].(string); ok && isCrossFileCanonicalEntityType(entityType) {
				return true
			}
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "file", "parsed_file_data":
			if rel, ok := env.Payload["relative_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		case "content":
			if rel, ok := env.Payload["content_path"].(string); ok && isCrossFileCanonicalPath(rel) {
				return true
			}
		}
	}
	return false
}

func isCrossFileCanonicalEntityType(entityType string) bool {
	trimmed := strings.TrimSpace(entityType)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "flux") {
		return true
	}
	switch lower {
	case "helmtemplatevalueusage", "helm_template_value_usage",
		"helmvaluedefinition", "helm_value_definition",
		"helmvalues", "helm_values",
		"helmchart", "helm_chart":
		return true
	default:
		return false
	}
}

func isCrossFileCanonicalPath(raw string) bool {
	cleaned := strings.ToLower(path.Clean(strings.TrimSpace(raw)))
	switch cleaned {
	case ".", "":
		return false
	}
	switch path.Ext(cleaned) {
	case ".yaml", ".yml":
		return true
	case ".tpl":
		return strings.HasPrefix(cleaned, "templates/") || strings.Contains(cleaned, "/templates/")
	default:
		return false
	}
}

func payloadStringList(payload map[string]any, key string) []string {
	if payload == nil {
		return nil
	}
	raw, ok := payload[key]
	if !ok {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func (f ProjectionFacts) recordLoadDuration(ctx context.Context, instruments *telemetry.Instruments, elapsed time.Duration) {
	if mode := f.EffectiveProjectionMode(); mode != "" && instruments != nil && instruments.ProjectorDeltaProjectionDuration != nil {
		instruments.ProjectorDeltaProjectionDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(
			attribute.String("mode", mode),
			attribute.String("stage", telemetry.DeltaProjectionStageLoadFacts),
		))
	}
}

// projectorAckContext lets a completed projection publish its durable queue ack
// during owner shutdown without inheriting a canceled worker context.
func projectorAckContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), defaultProjectorAckShutdownTimeout)
}

func projectorClaimCanceled(ctx context.Context, err error) bool {
	return ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}
