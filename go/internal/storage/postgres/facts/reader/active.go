// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reader

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
)

// overlayTelemetry labels the delta-overlay outcomes of this reader. It has no
// counter of its own: outcomes land on the span event and refusal WARN lines.
var overlayTelemetry = overlay.Telemetry{
	Read:      "fact_reader",
	Subject:   "fact reader",
	SpanEvent: "fact_reader.delta_union",
}

// ListActiveFactsByKinds implements FactReader. Outside WithSnapshot it opens
// its own snapshot for the call.
func (r *Reader) ListActiveFactsByKinds(ctx context.Context, factKinds []string) ([]facts.Envelope, error) {
	kinds := cleanKinds(factKinds)
	if len(kinds) == 0 {
		return nil, nil
	}
	if r.snapshot == nil {
		var loaded []facts.Envelope
		err := r.WithSnapshot(ctx, func(bound FactReader) error {
			var err error
			loaded, err = bound.ListActiveFactsByKinds(ctx, kinds)
			return err
		})
		return loaded, err
	}
	started := time.Now()
	snapEnv := r.snapshot.Env()
	active, pages, err := r.readKinds(ctx, kinds, nil)
	if err != nil {
		return nil, r.recordRowLimitExceeded(ctx, err)
	}
	targets, err := r.snapshot.DeltaTargets(ctx)
	if err != nil {
		overlay.RecordFailure(ctx, overlayTelemetry)
		return nil, err
	}
	var base []facts.Envelope
	if pairs := basePairs(targets); len(pairs.scopes) > 0 {
		var basePages int
		base, basePages, err = r.readKinds(ctx, kinds, &pairs)
		if err != nil {
			overlay.RecordFailure(ctx, overlayTelemetry)
			return nil, r.recordRowLimitExceeded(ctx, err)
		}
		pages += basePages
	}
	merged, refusals, err := overlay.BaseWithRefusals(ctx, snapEnv, overlayTelemetry, targets, active, base)
	if err != nil {
		return nil, err
	}
	if refusal := deltaBaseRefusal(refusals); refusal != nil {
		return nil, refusal
	}
	if err := refuseUnreachedDeltaBases(ctx, snapEnv, targets, active, base); err != nil {
		return nil, err
	}
	if len(merged) > r.env.MaxRows {
		return nil, r.recordRowLimitExceeded(ctx, &RowLimitExceededError{
			Read:  "list active facts by kind",
			Limit: r.env.MaxRows,
		})
	}
	sortByKeyset(merged)
	trace.SpanFromContext(ctx).AddEvent("fact_reader.active_read", trace.WithAttributes(
		attribute.Int("kinds", len(kinds)),
		attribute.Int("pages", pages),
		attribute.Int("active_rows", len(active)),
		attribute.Int("returned_rows", len(merged)),
		attribute.Int64("duration_ms", time.Since(started).Milliseconds()),
	))
	return merged, nil
}

// candidatePairs are parallel (scope_id, generation_id) arrays of delta-base
// candidate generations.
type candidatePairs struct{ scopes, generations []string }

// basePairs lists the candidate base generations of every delta-active target
// that needs a base scan, the same targets overlay.BaseGenerations selects:
// an incremental delta, or a legacy delta with a baseline commit.
func basePairs(targets []overlay.Target) candidatePairs {
	var pairs candidatePairs
	for _, target := range targets {
		if target.Commits.Baseline == "" && !target.DeltaIncremental {
			continue
		}
		for _, generationID := range target.BaseCandidates {
			pairs.scopes = append(pairs.scopes, target.ScopeID)
			pairs.generations = append(pairs.generations, generationID)
		}
	}
	return pairs
}

// readKinds reads every kind's pages: the active generation, or, when base is
// set, the candidate delta-base generations.
func (r *Reader) readKinds(ctx context.Context, kinds []string, base *candidatePairs) ([]facts.Envelope, int, error) {
	queryer := r.snapshot.Env().DB
	var loaded []facts.Envelope
	totalPages := 0
	for _, kind := range kinds {
		p := pager{
			queryer:    queryer,
			query:      activeQuery(kind),
			limit:      r.env.PageSize,
			maxRows:    r.env.MaxRows - len(loaded),
			totalLimit: r.env.MaxRows,
			label:      "list active facts by kind",
		}
		if base != nil {
			p.query, p.extra, p.label = baseQuery(kind), []any{base.scopes, base.generations}, "list delta base facts by kind"
		}
		rows, pages, err := p.drain(ctx,
			[]any{kind, emptyCursor.scopeID, emptyCursor.generationID, emptyCursor.observedAt, emptyCursor.factID},
			func(last facts.Envelope) []any {
				c := cursorAfter(last)
				return []any{kind, c.scopeID, c.generationID, c.observedAt, c.factID}
			})
		if err != nil {
			return nil, totalPages, err
		}
		totalPages += pages
		loaded = append(loaded, rows...)
	}
	return loaded, totalPages, nil
}

// recordRowLimitExceeded emits a span event and structured WARN when err wraps
// *RowLimitExceededError, and returns err unchanged.
func (r *Reader) recordRowLimitExceeded(ctx context.Context, err error) error {
	var limitErr *RowLimitExceededError
	if !errors.As(err, &limitErr) {
		return err
	}
	trace.SpanFromContext(ctx).AddEvent("fact_reader.row_limit_exceeded", trace.WithAttributes(
		attribute.String("read", limitErr.Read),
		attribute.Int("row_limit", limitErr.Limit),
	))
	if r.env.Logger != nil {
		r.env.Logger.WarnContext(ctx, "fact reader row limit exceeded",
			"read", limitErr.Read,
			"row_limit", limitErr.Limit,
		)
	}
	return err
}

// sortByKeyset orders rows by (fact_kind, scope_id, generation_id,
// observed_at, fact_id), the documented result order. overlay.Base orders by
// (observed_at, fact_id), which would interleave scopes and kinds.
func sortByKeyset(rows []facts.Envelope) {
	slices.SortStableFunc(rows, func(a, b facts.Envelope) int {
		if c := strings.Compare(a.FactKind, b.FactKind); c != 0 {
			return c
		}
		if c := strings.Compare(a.ScopeID, b.ScopeID); c != 0 {
			return c
		}
		if c := strings.Compare(a.GenerationID, b.GenerationID); c != 0 {
			return c
		}
		if c := a.ObservedAt.Compare(b.ObservedAt); c != 0 {
			return c
		}
		return strings.Compare(a.FactID, b.FactID)
	})
}

// refuseUnreachedDeltaBases fail-closes every delta-active target that needs a
// base even when this kind set returned no live rows for that scope.
// overlay.BaseWithRefusals only resolves scopes present in the active or base
// pages, so a missing or retention-pruned base would otherwise succeed with a
// silently incomplete cross-scope dataset. A valid unpruned base with zero
// rows of factKinds still succeeds.
func refuseUnreachedDeltaBases(
	ctx context.Context,
	env overlay.Env,
	targets []overlay.Target,
	active, base []facts.Envelope,
) error {
	reached := make(map[string]struct{})
	for _, scopeID := range overlay.ScopeIDs(active, base) {
		reached[scopeID] = struct{}{}
	}
	var (
		legacy      []overlay.LegacyBaseRequest
		incremental []deltachain.BatchRequest
		unreached   []overlay.Target
	)
	for _, target := range targets {
		if target.Commits.Baseline == "" && !target.DeltaIncremental {
			continue
		}
		if _, ok := reached[target.ScopeID]; ok {
			continue
		}
		unreached = append(unreached, target)
		if target.DeltaIncremental {
			incremental = append(incremental, deltachain.BatchRequest{
				ScopeID:      target.ScopeID,
				GenerationID: target.GenerationID,
				Commits:      target.Commits,
			})
			continue
		}
		legacy = append(legacy, overlay.LegacyBaseRequest{
			ScopeID:      target.ScopeID,
			GenerationID: target.GenerationID,
			Commits:      target.Commits,
		})
	}
	if len(unreached) == 0 {
		return nil
	}
	var refusals []overlay.Refusal
	if len(legacy) > 0 {
		resolved, err := overlay.ResolveLegacyBases(ctx, env, legacy)
		if err != nil {
			overlay.RecordFailure(ctx, overlayTelemetry)
			return err
		}
		for _, target := range unreached {
			if target.DeltaIncremental {
				continue
			}
			resolution := resolved[target.ScopeID]
			if resolution.Refused != nil {
				refusals = append(refusals, overlay.Refusal{
					Target: target, Outcome: overlay.BaseMissing, ProbeErr: resolution.ProbeErr,
				})
			}
		}
	}
	if len(incremental) > 0 {
		resolved, err := deltachain.ResolveBatch(ctx, env.DB, env.Logger, incremental)
		if err != nil {
			overlay.RecordFailure(ctx, overlayTelemetry)
			return err
		}
		for _, target := range unreached {
			if !target.DeltaIncremental {
				continue
			}
			resolution := resolved[target.ScopeID]
			if resolution.Refused != nil {
				refusals = append(refusals, overlay.Refusal{
					Target: target, Outcome: overlay.BaseMissing, ProbeErr: resolution.ProbeErr,
				})
			}
		}
	}
	return deltaBaseRefusal(refusals)
}
