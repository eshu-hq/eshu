// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

// Closed delta-baseline fence phases.
const (
	DeltaBaselinePhasePreflight = "preflight"
	DeltaBaselinePhaseAck       = "ack"
)

// Closed delta-baseline refusal failure classes.
const (
	DeltaBaselineMismatchClass                = "projector_delta_baseline_mismatch"
	DeltaBaselineMismatchAfterProjectionClass = "projector_delta_baseline_mismatch_after_projection"
	DeltaBaselineBaseMissingClass             = "projector_delta_base_missing"
)

// DeltaBaseMissingError fails a delta fact load closed when no projected base
// full generation exists at the delta's baseline commit.
type DeltaBaseMissingError struct {
	ScopeID            string
	GenerationID       string
	BaselineCommitSHA  string
	UnionBaseCommitSHA string
}

// Error reports the missing base without embedding commit SHAs.
func (e *DeltaBaseMissingError) Error() string {
	return "delta base full generation is missing for scope " + e.ScopeID +
		" generation " + e.GenerationID + ": refusing delta projection"
}

// DeltaUnionOutcome is the closed result of one delta-base union read.
type DeltaUnionOutcome string

const (
	// DeltaUnionBaseFound means the delta overlaid its base full generation.
	DeltaUnionBaseFound DeltaUnionOutcome = "union_base_found"
	// DeltaUnionBaseMissingRefused means no projected base full generation exists.
	DeltaUnionBaseMissingRefused DeltaUnionOutcome = "union_base_missing_refused"
	// DeltaUnionResolveFailed means the union target/base lookup failed transiently.
	DeltaUnionResolveFailed DeltaUnionOutcome = "union_resolve_failed"
	// DeltaUnionScopeMismatch means the loaded delta carries no delta_generation repository fact.
	DeltaUnionScopeMismatch DeltaUnionOutcome = "union_scope_mismatch"
	// DeltaUnionFastPath means a pending delta loaded only its own changed/deleted facts.
	DeltaUnionFastPath DeltaUnionOutcome = "fast_path"
	// DeltaUnionCrossFileFallback means a pending delta fell back to full chain union.
	DeltaUnionCrossFileFallback DeltaUnionOutcome = "union_cross_file_fallback"
	// DeltaUnionRebuild means an active/rebuilt delta loaded the full chain union.
	DeltaUnionRebuild DeltaUnionOutcome = "union_rebuild"
)

// IsProjectableUnion reports whether outcome represents a valid union load.
func (o DeltaUnionOutcome) IsProjectableUnion() bool {
	switch o {
	case DeltaUnionBaseFound, DeltaUnionCrossFileFallback, DeltaUnionRebuild:
		return true
	default:
		return false
	}
}

// DeltaBaselineOutcome is the closed result of one fence decision.
type DeltaBaselineOutcome string

// Fence outcomes.
const (
	DeltaBaselineFull                 DeltaBaselineOutcome = "full"
	DeltaBaselineUnfenced             DeltaBaselineOutcome = "unfenced"
	DeltaBaselineAlreadyActive        DeltaBaselineOutcome = "already_active"
	DeltaBaselineMatched              DeltaBaselineOutcome = "matched"
	DeltaBaselineRefusedActiveDiffers DeltaBaselineOutcome = "refused_active_differs"
	DeltaBaselineRefusedNoActive      DeltaBaselineOutcome = "refused_no_active"
	DeltaBaselineRefusedBaseMissing   DeltaBaselineOutcome = "refused_base_missing"
	DeltaBaselineTargetMissing        DeltaBaselineOutcome = "target_missing"
	DeltaBaselineTargetSuperseded     DeltaBaselineOutcome = "target_superseded"
)

// Refused reports whether the outcome refuses the delta.
func (o DeltaBaselineOutcome) Refused() bool {
	switch o {
	case DeltaBaselineRefusedActiveDiffers, DeltaBaselineRefusedNoActive, DeltaBaselineRefusedBaseMissing:
		return true
	default:
		return false
	}
}

// Counted reports whether the outcome is a label of the fence counter.
func (o DeltaBaselineOutcome) Counted() bool {
	switch o {
	case DeltaBaselineUnfenced, DeltaBaselineAlreadyActive, DeltaBaselineMatched,
		DeltaBaselineRefusedActiveDiffers, DeltaBaselineRefusedNoActive,
		DeltaBaselineRefusedBaseMissing:
		return true
	default:
		return false
	}
}

// DeltaBaselineState is what the fence reads for one claimed generation.
type DeltaBaselineState struct {
	TargetFound        bool
	TargetStatus       scope.GenerationStatus
	IsDelta            bool
	BaselineCommitSHA  string
	UnionBaseCommitSHA string
	ActiveGenerationID string
	ActiveCommitSHA    string
}

// DecideDeltaBaseline applies the delta-baseline fence decision table.
func DecideDeltaBaseline(state DeltaBaselineState) DeltaBaselineOutcome {
	baseline := strings.TrimSpace(state.BaselineCommitSHA)
	switch {
	case !state.TargetFound:
		return DeltaBaselineTargetMissing
	case baseline == "" && !state.IsDelta:
		return DeltaBaselineFull
	case baseline == "":
		return DeltaBaselineUnfenced
	case state.TargetStatus == scope.GenerationStatusActive:
		return DeltaBaselineAlreadyActive
	case state.TargetStatus == scope.GenerationStatusSuperseded:
		return DeltaBaselineTargetSuperseded
	case strings.TrimSpace(state.ActiveGenerationID) == "":
		return DeltaBaselineRefusedNoActive
	case strings.TrimSpace(state.ActiveCommitSHA) == baseline:
		return DeltaBaselineMatched
	default:
		return DeltaBaselineRefusedActiveDiffers
	}
}

// DeltaBaselineRefusal describes one refusal for the fence's mark statement
// and operator log.
type DeltaBaselineRefusal struct {
	Phase   string
	Outcome DeltaBaselineOutcome
	State   DeltaBaselineState
}

// FailureClass returns the failure_class the refusal writes on the work row.
func (r DeltaBaselineRefusal) FailureClass() string {
	if r.Outcome == DeltaBaselineRefusedBaseMissing {
		return DeltaBaselineBaseMissingClass
	}
	if r.Phase == DeltaBaselinePhaseAck {
		return DeltaBaselineMismatchAfterProjectionClass
	}
	return DeltaBaselineMismatchClass
}

// ActiveCommitForLog returns the active commit, or "none" when the scope has
// no active generation.
func (r DeltaBaselineRefusal) ActiveCommitForLog() string {
	if strings.TrimSpace(r.State.ActiveGenerationID) == "" {
		return "none"
	}
	return strings.TrimSpace(r.State.ActiveCommitSHA)
}

// DeltaBaselineFence reads and enforces the delta-baseline fence for claimed
// projector work.
type DeltaBaselineFence interface {
	ReadDeltaBaseline(context.Context, ScopeGenerationWork) (DeltaBaselineState, error)
	RefuseDeltaBaseline(context.Context, ScopeGenerationWork, DeltaBaselineRefusal) error
}

// DeltaProjectionContext carries per-run delta projection metadata on ctx.
type DeltaProjectionContext struct {
	Mode              string
	BaseGenerationIDs []string
}

type deltaProjectionContextKey struct{}

// WithDeltaProjectionContext returns a child context carrying meta.
func WithDeltaProjectionContext(ctx context.Context, meta DeltaProjectionContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	meta.BaseGenerationIDs = slices.Clone(meta.BaseGenerationIDs)
	return context.WithValue(ctx, deltaProjectionContextKey{}, meta)
}

// DeltaProjectionContextFrom extracts DeltaProjectionContext from ctx, or a
// zero value when unset.
func DeltaProjectionContextFrom(ctx context.Context) DeltaProjectionContext {
	if ctx == nil {
		return DeltaProjectionContext{}
	}
	meta, _ := ctx.Value(deltaProjectionContextKey{}).(DeltaProjectionContext)
	return meta
}

// ProjectionFacts is one claimed generation's projection input as the fact
// store loaded it, parameterized over the fact envelope type E.
type ProjectionFacts[E any] struct {
	Facts                  []E
	UnionBaseGenerationID  string
	UnionBaseGenerationIDs []string
	UnionOutcome           DeltaUnionOutcome
	UnionChained           bool
	FastPath               bool
	ProjectionMode         string
}

// ProjectionGeneration returns generation prepared for Project.
func (f ProjectionFacts[E]) ProjectionGeneration(generation scope.ScopeGeneration) (scope.ScopeGeneration, error) {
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
// prior chain generation IDs to ctx.
func (f ProjectionFacts[E]) WithProjectionContext(ctx context.Context) context.Context {
	mode := f.EffectiveProjectionMode()
	if mode == "" && len(f.UnionBaseGenerationIDs) == 0 {
		return ctx
	}
	return WithDeltaProjectionContext(ctx, DeltaProjectionContext{
		Mode:              mode,
		BaseGenerationIDs: f.UnionBaseGenerationIDs,
	})
}

// EffectiveProjectionMode returns the closed delta_projection_mode label for
// this load, or "" for non-delta / legacy single-generation loads.
func (f ProjectionFacts[E]) EffectiveProjectionMode() string {
	if f.ProjectionMode != "" {
		return f.ProjectionMode
	}
	if f.FastPath {
		return "fast_path"
	}
	switch f.UnionOutcome {
	case DeltaUnionFastPath:
		return "fast_path"
	case DeltaUnionCrossFileFallback:
		return "union_cross_file_fallback"
	case DeltaUnionRebuild, DeltaUnionBaseFound:
		return "union_rebuild"
	default:
		return ""
	}
}
