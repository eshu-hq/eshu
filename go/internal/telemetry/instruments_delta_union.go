// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Closed mode values for eshu_dp_projector_delta_projection_duration_seconds
// and structured delta_projection_mode log fields.
const (
	DeltaProjectionModeFastPath               = "fast_path"
	DeltaProjectionModeUnionRebuild           = "union_rebuild"
	DeltaProjectionModeUnionCrossFileFallback = "union_cross_file_fallback"
)

// Closed stage values for eshu_dp_projector_delta_projection_duration_seconds.
const (
	DeltaProjectionStageLoadFacts       = "load_facts"
	DeltaProjectionStageBuildProjection = "build_projection"
	DeltaProjectionStageCanonicalWrite  = "canonical_write"
	DeltaProjectionStageContentWrite    = "content_write"
)

// deltaUnionFactCountBuckets bounds the union fact-count histogram: delta
// generations stay small while their base can reach six figures.
var deltaUnionFactCountBuckets = []float64{10, 100, 1000, 10000, 50000, 100000, 250000}

// registerProjectorDeltaUnion registers the #7797 and Incremental Indexing v2
// delta-projection instruments on inst: one counter of union/fast-path read
// outcomes, one histogram of the fact counts behind each decision, and one
// per-stage duration histogram reusing projectorStageDurationBuckets. Labels
// stay bounded: outcome is the closed projector.DeltaUnionOutcome set
// (union_base_found, union_base_missing_refused, union_resolve_failed,
// union_scope_mismatch, fast_path, union_cross_file_fallback, union_rebuild),
// kind is base, delta, or union, mode is fast_path/union_rebuild/
// union_cross_file_fallback, and stage is load_facts/build_projection/
// canonical_write/content_write. Commit SHAs, scope ids, and generation ids
// never become labels.
func registerProjectorDeltaUnion(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ProjectorDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_projector_delta_union_total",
		metric.WithDescription("Delta-base union and fast-path fact-load decisions by outcome (#7797): "+
			"union_base_found (the delta projected over its base full generation), "+
			"union_base_missing_refused (no projected base, the delta was refused), "+
			"union_resolve_failed (non-refusal lookup error, the work retries), "+
			"union_scope_mismatch (resolved union with no delta_generation fact, loaded additively with a WARN), "+
			"fast_path (pending delta loaded only its own changed/deleted facts with zero base rows), "+
			"union_cross_file_fallback (pending delta fell back to full chain union for cross-file Helm/Flux canonical rules), or "+
			"union_rebuild (active or no-prior-active delta loaded full chain union for from-empty convergence)"),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaUnion counter: %w", err)
	}
	if inst.ProjectorDeltaUnionFacts, err = meter.Int64Histogram(
		"eshu_dp_projector_delta_union_facts",
		metric.WithDescription("Fact counts behind one delta-base union or fast-path read (#7797), by outcome and kind (base, delta, union)"),
		metric.WithExplicitBucketBoundaries(deltaUnionFactCountBuckets...),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaUnionFacts histogram: %w", err)
	}
	if inst.ProjectorDeltaProjectionDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_delta_projection_duration_seconds",
		metric.WithDescription("Delta projection substage wall time in seconds, by closed mode (fast_path, union_rebuild, union_cross_file_fallback) and stage (load_facts, build_projection, canonical_write, content_write)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(projectorStageDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaProjectionDuration histogram: %w", err)
	}
	return nil
}
