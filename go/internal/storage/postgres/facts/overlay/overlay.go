// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Outcome label values recorded by delta-overlay readers, one per delta-active
// scope reached. Only BaseFound adds base rows; every other outcome returns
// that scope's delta rows only.
const (
	// BaseFound records a resolved base whose surviving rows were merged.
	BaseFound = "union_base_found"
	// BaseUnmatched records a resolved base with no matching candidate rows.
	BaseUnmatched = "union_base_unmatched"
	// BaseMissing records a missing, pruned, or probe-failed delta base.
	BaseMissing = "union_base_missing"
	// ScopeMismatch records a delta lacking a delta_generation repository fact.
	ScopeMismatch = "union_scope_mismatch"
	// NoBaseline records a legacy delta without a recorded baseline commit.
	NoBaseline = "union_no_baseline"
	// ResolveFailed records a storage error while resolving overlay inputs.
	ResolveFailed = "union_resolve_failed"
)

// QueryExecMode pins a custom plan on the overlay inputs read, whose
// stable_fact_key = ANY($3) is a residual Filter.
const QueryExecMode = pgx.QueryExecModeCacheDescribe

// candidates holds one resolved delta-active scope with its candidate base rows.
type candidates struct {
	target      Target
	baseID      string
	chainGenIDs []string
	rows        []facts.Envelope
}

// Base adds, for every delta-active target among the active and base-candidate
// rows' scopes, the base rows that facts.OverlayDeltaBase keeps.
func Base(
	ctx context.Context,
	env Env,
	sink Telemetry,
	targets []Target,
	active, base []facts.Envelope,
) ([]facts.Envelope, error) {
	loaded, _, err := BaseWithRefusals(ctx, env, sink, targets, active, base)
	return loaded, err
}

// BaseWithRefusals overlays legacy and incremental delta chains for all
// reached scopes, resolving all legacy bases in at most two statements and all
// incremental chains in at most two statements via deltachain.ResolveBatch.
func BaseWithRefusals(
	ctx context.Context,
	env Env,
	sink Telemetry,
	targets []Target,
	active, base []facts.Envelope,
) ([]facts.Envelope, []Refusal, error) {
	reached := make(map[string]struct{})
	for _, scopeID := range ScopeIDs(active, base) {
		reached[scopeID] = struct{}{}
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(target Target) bool {
		_, ok := reached[target.ScopeID]
		return !ok
	})
	if len(targets) == 0 {
		return active, nil, nil
	}
	tally := newTally(sink)
	defer recordSpan(ctx, tally)
	baseByScope := make(map[string][]facts.Envelope)
	for _, row := range base {
		baseByScope[row.ScopeID] = append(baseByScope[row.ScopeID], row)
	}
	var (
		requests           []LegacyBaseRequest
		legacyRequested    []Target
		incrementalReqs    []deltachain.BatchRequest
		incrementalTargets []Target
	)
	for _, target := range targets {
		if target.DeltaIncremental {
			incrementalTargets = append(incrementalTargets, target)
			incrementalReqs = append(incrementalReqs, deltachain.BatchRequest{
				ScopeID:      target.ScopeID,
				GenerationID: target.GenerationID,
				Commits:      target.Commits,
			})
			continue
		}
		if target.Commits.Baseline == "" {
			recordOutcome(ctx, tally, NoBaseline)
			continue
		}
		requests = append(requests, LegacyBaseRequest{ScopeID: target.ScopeID, GenerationID: target.GenerationID, Commits: target.Commits})
		legacyRequested = append(legacyRequested, target)
	}
	var resolved map[string]LegacyBaseResolution
	if len(requests) > 0 {
		var err error
		resolved, err = ResolveLegacyBases(ctx, env, requests)
		if err != nil {
			recordOutcome(ctx, tally, ResolveFailed)
			return nil, nil, err
		}
	}
	var resolvedChains map[string]deltachain.BatchResolution
	if len(incrementalReqs) > 0 {
		var err error
		resolvedChains, err = deltachain.ResolveBatch(ctx, env.DB, env.Logger, incrementalReqs)
		if err != nil {
			recordOutcome(ctx, tally, ResolveFailed)
			return nil, nil, err
		}
	}
	overlays, refusals := collectCandidates(ctx, env, sink, tally, legacyRequested, resolved, incrementalTargets, resolvedChains, baseByScope)
	if len(overlays) == 0 {
		return active, refusals, nil
	}
	inputsByScopeGen, err := readInputs(ctx, env.DB, overlays)
	if err != nil {
		recordOutcome(ctx, tally, ResolveFailed)
		return nil, nil, err
	}
	merged, overlayRefusals := mergeCandidates(ctx, env, sink, tally, active, overlays, inputsByScopeGen)
	return merged, append(refusals, overlayRefusals...), nil
}

func collectCandidates(
	ctx context.Context,
	env Env,
	sink Telemetry,
	tally *tallyState,
	legacyRequested []Target,
	resolved map[string]LegacyBaseResolution,
	incrementalTargets []Target,
	resolvedChains map[string]deltachain.BatchResolution,
	baseByScope map[string][]facts.Envelope,
) ([]candidates, []Refusal) {
	var refusals []Refusal
	var overlays []candidates
	for _, target := range legacyRequested {
		resolution := resolved[target.ScopeID]
		if resolution.Refused != nil {
			recordOutcome(ctx, tally, BaseMissing)
			warn(ctx, env, sink, target, "delta base missing: returning the delta's rows only")
			refusals = append(refusals, Refusal{Target: target, Outcome: BaseMissing, ProbeErr: resolution.ProbeErr})
			continue
		}
		rows := slices.DeleteFunc(slices.Clone(baseByScope[target.ScopeID]), func(row facts.Envelope) bool {
			return row.GenerationID != resolution.BaseID
		})
		if len(rows) == 0 {
			recordOutcome(ctx, tally, BaseUnmatched)
			continue
		}
		overlays = append(overlays, candidates{
			target:      target,
			baseID:      resolution.BaseID,
			chainGenIDs: []string{resolution.BaseID, target.GenerationID},
			rows:        rows,
		})
	}
	for _, target := range incrementalTargets {
		res := resolvedChains[target.ScopeID]
		if res.Refused != nil {
			recordOutcome(ctx, tally, BaseMissing)
			warn(ctx, env, sink, target, "delta base missing: returning the delta's rows only")
			refusals = append(refusals, Refusal{Target: target, Outcome: BaseMissing, ProbeErr: res.ProbeErr})
			continue
		}
		priorSet := make(map[string]struct{}, len(res.Chain)-1)
		chainGenIDs := make([]string, 0, len(res.Chain))
		for i, link := range res.Chain {
			chainGenIDs = append(chainGenIDs, link.GenerationID)
			if i < len(res.Chain)-1 {
				priorSet[link.GenerationID] = struct{}{}
			}
		}
		rows := slices.DeleteFunc(slices.Clone(baseByScope[target.ScopeID]), func(row facts.Envelope) bool {
			_, ok := priorSet[row.GenerationID]
			return !ok
		})
		if len(rows) == 0 {
			recordOutcome(ctx, tally, BaseUnmatched)
			continue
		}
		overlays = append(overlays, candidates{
			target:      target,
			baseID:      res.Chain[0].GenerationID,
			chainGenIDs: chainGenIDs,
			rows:        rows,
		})
	}
	return overlays, refusals
}

func mergeCandidates(
	ctx context.Context,
	env Env,
	sink Telemetry,
	tally *tallyState,
	active []facts.Envelope,
	overlays []candidates,
	inputsByScopeGen map[scopeGenKey][]facts.Envelope,
) ([]facts.Envelope, []Refusal) {
	var refusals []Refusal
	merged := slices.Clone(active)
	seen := make(map[string]struct{}, len(active))
	for _, row := range active {
		seen[row.FactID] = struct{}{}
	}
	for _, item := range overlays {
		if len(item.chainGenIDs) <= 2 {
			delta := inputsByScopeGen[scopeGenKey{scopeID: item.target.ScopeID, generationID: item.target.GenerationID}]
			scope := facts.ParseDeltaScope(delta)
			if !scope.IsDelta {
				recordOutcome(ctx, tally, ScopeMismatch)
				warn(ctx, env, sink, item.target, "delta carries no delta_generation repository fact: returning the delta's rows only")
				refusals = append(refusals, Refusal{Target: item.target, Outcome: ScopeMismatch})
				continue
			}
			for _, row := range facts.OverlayDeltaBase(item.rows, delta, scope) {
				if row.GenerationID != item.baseID {
					continue
				}
				if _, dup := seen[row.FactID]; dup {
					continue
				}
				seen[row.FactID] = struct{}{}
				merged = append(merged, row)
			}
			recordOutcome(ctx, tally, BaseFound)
			continue
		}
		kept, scopeMismatch := deltachain.FoldOverlayCandidates(
			item.chainGenIDs,
			item.rows,
			func(genID string) []facts.Envelope {
				return inputsByScopeGen[scopeGenKey{scopeID: item.target.ScopeID, generationID: genID}]
			},
		)
		if scopeMismatch {
			recordOutcome(ctx, tally, ScopeMismatch)
			warn(ctx, env, sink, item.target, "delta carries no delta_generation repository fact: returning the delta's rows only")
			refusals = append(refusals, Refusal{Target: item.target, Outcome: ScopeMismatch})
			continue
		}
		for _, row := range kept {
			if _, dup := seen[row.FactID]; dup {
				continue
			}
			seen[row.FactID] = struct{}{}
			merged = append(merged, row)
		}
		recordOutcome(ctx, tally, BaseFound)
	}
	slices.SortStableFunc(merged, func(a, b facts.Envelope) int {
		if c := a.ObservedAt.Compare(b.ObservedAt); c != 0 {
			return c
		}
		return strings.Compare(a.FactID, b.FactID)
	})
	return merged, refusals
}

// BaseGenerations returns the sorted, deduplicated candidate base generation
// IDs across targets and reports whether any target requires a base scan.
func BaseGenerations(targets []Target) ([]string, bool) {
	ids := []string{}
	scan := false
	for _, target := range targets {
		if target.Commits.Baseline == "" && !target.DeltaIncremental {
			continue
		}
		scan = true
		ids = append(ids, target.BaseCandidates...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), scan
}

// ScopeIDs returns the sorted, deduplicated scope IDs appearing in groups.
func ScopeIDs(groups ...[]facts.Envelope) []string {
	var ids []string
	for _, group := range groups {
		for _, row := range group {
			ids = append(ids, row.ScopeID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// ReadTargets executes TargetsQuery and decodes every active delta target.
func ReadTargets(ctx context.Context, queryer db.Queryer) ([]Target, error) {
	rows, err := queryer.QueryContext(ctx, TargetsQuery)
	if err != nil {
		return nil, fmt.Errorf("read delta overlay targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var targets []Target
	for rows.Next() {
		var target Target
		var baseline, unionBase, candidateJSON string
		if err := rows.Scan(&target.ScopeID, &target.GenerationID, &baseline, &unionBase, &candidateJSON, &target.DeltaIncremental); err != nil {
			return nil, fmt.Errorf("read delta overlay targets: %w", err)
		}
		if err := json.Unmarshal([]byte(candidateJSON), &target.BaseCandidates); err != nil {
			return nil, fmt.Errorf("read delta overlay targets: decode base candidates of %s: %w", target.ScopeID, err)
		}
		target.Commits = deltachain.CommitsFor(baseline, unionBase)
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read delta overlay targets: %w", err)
	}
	return targets, nil
}

type scopeGenKey struct {
	scopeID      string
	generationID string
}

func readInputs(ctx context.Context, queryer db.Queryer, overlays []candidates) (map[scopeGenKey][]facts.Envelope, error) {
	scopeIDs := make([]string, 0, len(overlays))
	generationIDs := make([]string, 0, len(overlays))
	var keys []string
	for _, item := range overlays {
		deltaGenIDs := item.chainGenIDs[1:]
		if len(deltaGenIDs) == 0 {
			deltaGenIDs = []string{item.target.GenerationID}
		}
		for _, genID := range deltaGenIDs {
			scopeIDs = append(scopeIDs, item.target.ScopeID)
			generationIDs = append(generationIDs, genID)
		}
		for _, row := range item.rows {
			if key := strings.TrimSpace(row.StableFactKey); key != "" {
				keys = append(keys, key)
			}
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	rows, err := queryer.QueryContext(ctx, InputsQuery, QueryExecMode, scopeIDs, generationIDs, keys)
	if err != nil {
		return nil, fmt.Errorf("read delta overlay inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	inputs := make(map[scopeGenKey][]facts.Envelope, len(generationIDs))
	for rows.Next() {
		row, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, fmt.Errorf("read delta overlay inputs: %w", err)
		}
		key := scopeGenKey{scopeID: row.ScopeID, generationID: row.GenerationID}
		inputs[key] = append(inputs[key], row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read delta overlay inputs: %w", err)
	}
	return inputs, nil
}

// Telemetry configures the metric counter, span event, and log prefix for one
// delta-overlay reader.
type Telemetry struct {
	// Read is the closed read label attached to counter and span-event attributes.
	Read string
	// Subject is the log message prefix for refusal WARN lines.
	Subject string
	// SpanEvent is the OpenTelemetry span event name recorded per call.
	SpanEvent string
	// Counter is the optional OpenTelemetry counter incremented per outcome.
	Counter metric.Int64Counter
}

type tallyState struct {
	sink     Telemetry
	outcomes map[string]int
}

func newTally(sink Telemetry) *tallyState {
	return &tallyState{sink: sink, outcomes: map[string]int{}}
}

func recordOutcome(ctx context.Context, tally *tallyState, outcome string) {
	tally.outcomes[outcome]++
	if tally.sink.Counter != nil {
		tally.sink.Counter.Add(context.WithoutCancel(ctx), 1,
			metric.WithAttributes(telemetry.AttrRead(tally.sink.Read), telemetry.AttrOutcome(outcome)))
	}
}

// RecordFailure records a single ResolveFailed decision on the counter and span.
func RecordFailure(ctx context.Context, sink Telemetry) {
	tally := newTally(sink)
	recordOutcome(ctx, tally, ResolveFailed)
	recordSpan(ctx, tally)
}

func recordSpan(ctx context.Context, tally *tallyState) {
	if len(tally.outcomes) == 0 {
		return
	}
	attrs := []attribute.KeyValue{attribute.String(telemetry.MetricDimensionRead, tally.sink.Read)}
	for _, outcome := range slices.Sorted(maps.Keys(tally.outcomes)) {
		attrs = append(attrs, attribute.Int(outcome, tally.outcomes[outcome]))
	}
	trace.SpanFromContext(ctx).AddEvent(tally.sink.SpanEvent, trace.WithAttributes(attrs...))
}

func warn(ctx context.Context, env Env, sink Telemetry, target Target, message string) {
	if env.Logger == nil {
		return
	}
	env.Logger.WarnContext(context.WithoutCancel(ctx), sink.Subject+" "+message,
		log.ScopeID(target.ScopeID),
		slog.String("generation_id", target.GenerationID),
		slog.String("delta_baseline_commit_sha", target.Commits.Baseline),
		slog.String("delta_union_base_commit_sha", target.Commits.UnionBase),
		slog.Bool("chained", target.Commits.Chained()),
	)
}
