// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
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

// Outcome label values a delta-overlay reader records, one per delta-active
// scope the read reached (#9991, #10003). Only union_base_found adds base
// rows; every other outcome returns that scope's delta rows only.
const (
	deltaOverlayBaseFound     = "union_base_found"
	deltaOverlayBaseUnmatched = "union_base_unmatched"
	deltaOverlayBaseMissing   = "union_base_missing"
	deltaOverlayScopeMismatch = "union_scope_mismatch"
	deltaOverlayNoBaseline    = "union_no_baseline"
	deltaOverlayResolveFailed = "union_resolve_failed"
)

// deltaOverlayQueryExecMode pins a custom plan on the overlay inputs read,
// whose stable_fact_key = ANY($3) is a residual Filter (#9586).
const deltaOverlayQueryExecMode = pgx.QueryExecModeCacheDescribe

// deltaOverlayTarget is one scope whose active generation is a delta.
type deltaOverlayTarget struct {
	scopeID          string
	generationID     string
	commits          deltachain.Commits
	baseCandidates   []string
	deltaIncremental bool
}

// deltaOverlayCandidates is one resolved delta-active scope with base rows.
type deltaOverlayCandidates struct {
	target      deltaOverlayTarget
	baseID      string
	chainGenIDs []string
	candidates  []facts.Envelope
}

// deltaOverlaySnapshot is one reader call's delta-overlay state: a FactStore
// clone bound to one read-only repeatable-read transaction, and the
// delta-target lookup, read at most once and shared by every leg of the call.
type deltaOverlaySnapshot struct {
	store       FactStore
	targets     []deltaOverlayTarget
	targetsRead bool
}

func (s FactStore) withDeltaOverlaySnapshot(ctx context.Context, read func(*deltaOverlaySnapshot) error) error {
	return withReadOnlyRepeatableRead(ctx, s.database, func(queryer db.Queryer) error {
		snapshot := &deltaOverlaySnapshot{store: s}
		snapshot.store.database = deltaOverlaySnapshotQueryer{Queryer: queryer}
		return read(snapshot)
	})
}

func (snapshot *deltaOverlaySnapshot) deltaTargets(ctx context.Context) ([]deltaOverlayTarget, error) {
	if snapshot.targetsRead {
		return snapshot.targets, nil
	}
	targets, err := snapshot.store.readDeltaOverlayTargets(ctx)
	if err != nil {
		return nil, err
	}
	snapshot.targets, snapshot.targetsRead = targets, true
	return targets, nil
}

type deltaOverlaySnapshotQueryer struct{ db.Queryer }

func (deltaOverlaySnapshotQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("delta overlay read snapshot is read-only")
}

func (q deltaOverlaySnapshotQueryer) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return deltaOverlayNestedTransaction{deltaOverlaySnapshotQueryer: q}, nil
}

type deltaOverlayNestedTransaction struct{ deltaOverlaySnapshotQueryer }

func (deltaOverlayNestedTransaction) Commit() error   { return nil }
func (deltaOverlayNestedTransaction) Rollback() error { return nil }

// overlayDeltaBase adds, for every delta-active target among the active and
// base-candidate rows' scopes, the base rows that facts.OverlayDeltaBase keeps.
func (s FactStore) overlayDeltaBase(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	targets []deltaOverlayTarget,
	active, base []facts.Envelope,
) ([]facts.Envelope, error) {
	loaded, _, err := s.overlayDeltaBaseWithRefusals(ctx, sink, targets, active, base)
	return loaded, err
}

// overlayDeltaBaseWithRefusals overlays legacy and incremental delta chains
// for all reached scopes, resolving all legacy bases in <= 2 statements and
// all incremental chains in <= 2 statements via deltachain.ResolveBatch.
func (s FactStore) overlayDeltaBaseWithRefusals(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	targets []deltaOverlayTarget,
	active, base []facts.Envelope,
) ([]facts.Envelope, []deltaOverlayRefusal, error) {
	reached := make(map[string]struct{})
	for _, scopeID := range deltaOverlayScopeIDs(active, base) {
		reached[scopeID] = struct{}{}
	}
	targets = slices.DeleteFunc(slices.Clone(targets), func(target deltaOverlayTarget) bool {
		_, ok := reached[target.scopeID]
		return !ok
	})
	if len(targets) == 0 {
		return active, nil, nil
	}
	tally := newDeltaOverlayTally(sink)
	defer s.recordDeltaOverlaySpan(ctx, tally)
	baseByScope := make(map[string][]facts.Envelope)
	for _, env := range base {
		baseByScope[env.ScopeID] = append(baseByScope[env.ScopeID], env)
	}
	var (
		requests           []deltaBaseRequest
		legacyRequested    []deltaOverlayTarget
		incrementalReqs    []deltachain.BatchRequest
		incrementalTargets []deltaOverlayTarget
	)
	for _, target := range targets {
		if target.deltaIncremental {
			incrementalTargets = append(incrementalTargets, target)
			incrementalReqs = append(incrementalReqs, deltachain.BatchRequest{
				ScopeID:      target.scopeID,
				GenerationID: target.generationID,
				Commits:      target.commits,
			})
			continue
		}
		if target.commits.Baseline == "" {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayNoBaseline)
			continue
		}
		requests = append(requests, deltaBaseRequest{scopeID: target.scopeID, generationID: target.generationID, commits: target.commits})
		legacyRequested = append(legacyRequested, target)
	}
	var resolved map[string]deltaBaseResolution
	if len(requests) > 0 {
		var err error
		resolved, err = s.resolveDeltaBases(ctx, requests)
		if err != nil {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayResolveFailed)
			return nil, nil, err
		}
	}
	var resolvedChains map[string]deltachain.BatchResolution
	if len(incrementalReqs) > 0 {
		var err error
		resolvedChains, err = deltachain.ResolveBatch(ctx, s.database, s.logger, incrementalReqs)
		if err != nil {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayResolveFailed)
			return nil, nil, err
		}
	}
	overlays, refusals := s.collectDeltaOverlayCandidates(ctx, sink, tally, legacyRequested, resolved, incrementalTargets, resolvedChains, baseByScope)
	if len(overlays) == 0 {
		return active, refusals, nil
	}
	inputsByScopeGen, err := s.readDeltaOverlayInputs(ctx, overlays)
	if err != nil {
		s.recordDeltaOverlay(ctx, tally, deltaOverlayResolveFailed)
		return nil, nil, err
	}
	merged, overlayRefusals := s.mergeDeltaOverlayCandidates(ctx, sink, tally, active, overlays, inputsByScopeGen)
	return merged, append(refusals, overlayRefusals...), nil
}

func (s FactStore) collectDeltaOverlayCandidates(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	tally *deltaOverlayTally,
	legacyRequested []deltaOverlayTarget,
	resolved map[string]deltaBaseResolution,
	incrementalTargets []deltaOverlayTarget,
	resolvedChains map[string]deltachain.BatchResolution,
	baseByScope map[string][]facts.Envelope,
) ([]deltaOverlayCandidates, []deltaOverlayRefusal) {
	var refusals []deltaOverlayRefusal
	var overlays []deltaOverlayCandidates
	for _, target := range legacyRequested {
		resolution := resolved[target.scopeID]
		if resolution.refused != nil {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseMissing)
			s.warnDeltaOverlay(ctx, sink, target, "delta base missing: returning the delta's rows only")
			refusals = append(refusals, deltaOverlayRefusal{target: target, outcome: deltaOverlayBaseMissing, probeErr: resolution.probeErr})
			continue
		}
		candidates := slices.DeleteFunc(slices.Clone(baseByScope[target.scopeID]), func(env facts.Envelope) bool {
			return env.GenerationID != resolution.baseID
		})
		if len(candidates) == 0 {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseUnmatched)
			continue
		}
		overlays = append(overlays, deltaOverlayCandidates{
			target:      target,
			baseID:      resolution.baseID,
			chainGenIDs: []string{resolution.baseID, target.generationID},
			candidates:  candidates,
		})
	}
	for _, target := range incrementalTargets {
		res := resolvedChains[target.scopeID]
		if res.Refused != nil {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseMissing)
			s.warnDeltaOverlay(ctx, sink, target, "delta base missing: returning the delta's rows only")
			refusals = append(refusals, deltaOverlayRefusal{target: target, outcome: deltaOverlayBaseMissing, probeErr: res.ProbeErr})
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
		candidates := slices.DeleteFunc(slices.Clone(baseByScope[target.scopeID]), func(env facts.Envelope) bool {
			_, ok := priorSet[env.GenerationID]
			return !ok
		})
		if len(candidates) == 0 {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseUnmatched)
			continue
		}
		overlays = append(overlays, deltaOverlayCandidates{
			target:      target,
			baseID:      res.Chain[0].GenerationID,
			chainGenIDs: chainGenIDs,
			candidates:  candidates,
		})
	}
	return overlays, refusals
}

func (s FactStore) mergeDeltaOverlayCandidates(
	ctx context.Context,
	sink deltaOverlayTelemetry,
	tally *deltaOverlayTally,
	active []facts.Envelope,
	overlays []deltaOverlayCandidates,
	inputsByScopeGen map[deltaOverlayScopeGenKey][]facts.Envelope,
) ([]facts.Envelope, []deltaOverlayRefusal) {
	var refusals []deltaOverlayRefusal
	merged := slices.Clone(active)
	seen := make(map[string]struct{}, len(active))
	for _, env := range active {
		seen[env.FactID] = struct{}{}
	}
	for _, overlay := range overlays {
		if len(overlay.chainGenIDs) <= 2 {
			delta := inputsByScopeGen[deltaOverlayScopeGenKey{scopeID: overlay.target.scopeID, generationID: overlay.target.generationID}]
			scope := facts.ParseDeltaScope(delta)
			if !scope.IsDelta {
				s.recordDeltaOverlay(ctx, tally, deltaOverlayScopeMismatch)
				s.warnDeltaOverlay(ctx, sink, overlay.target, "delta carries no delta_generation repository fact: returning the delta's rows only")
				refusals = append(refusals, deltaOverlayRefusal{target: overlay.target, outcome: deltaOverlayScopeMismatch})
				continue
			}
			for _, env := range facts.OverlayDeltaBase(overlay.candidates, delta, scope) {
				if env.GenerationID != overlay.baseID {
					continue
				}
				if _, dup := seen[env.FactID]; dup {
					continue
				}
				seen[env.FactID] = struct{}{}
				merged = append(merged, env)
			}
			s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseFound)
			continue
		}
		kept, scopeMismatch := deltachain.FoldOverlayCandidates(
			overlay.chainGenIDs,
			overlay.candidates,
			func(genID string) []facts.Envelope {
				return inputsByScopeGen[deltaOverlayScopeGenKey{scopeID: overlay.target.scopeID, generationID: genID}]
			},
		)
		if scopeMismatch {
			s.recordDeltaOverlay(ctx, tally, deltaOverlayScopeMismatch)
			s.warnDeltaOverlay(ctx, sink, overlay.target, "delta carries no delta_generation repository fact: returning the delta's rows only")
			refusals = append(refusals, deltaOverlayRefusal{target: overlay.target, outcome: deltaOverlayScopeMismatch})
			continue
		}
		for _, env := range kept {
			if _, dup := seen[env.FactID]; dup {
				continue
			}
			seen[env.FactID] = struct{}{}
			merged = append(merged, env)
		}
		s.recordDeltaOverlay(ctx, tally, deltaOverlayBaseFound)
	}
	slices.SortStableFunc(merged, func(a, b facts.Envelope) int {
		if c := a.ObservedAt.Compare(b.ObservedAt); c != 0 {
			return c
		}
		return strings.Compare(a.FactID, b.FactID)
	})
	return merged, refusals
}

func deltaOverlayBaseGenerations(targets []deltaOverlayTarget) ([]string, bool) {
	ids := []string{}
	scan := false
	for _, target := range targets {
		if target.commits.Baseline == "" && !target.deltaIncremental {
			continue
		}
		scan = true
		ids = append(ids, target.baseCandidates...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), scan
}

func deltaOverlayScopeIDs(groups ...[]facts.Envelope) []string {
	var ids []string
	for _, group := range groups {
		for _, env := range group {
			ids = append(ids, env.ScopeID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s FactStore) readDeltaOverlayTargets(ctx context.Context) ([]deltaOverlayTarget, error) {
	rows, err := s.database.QueryContext(ctx, deltaOverlayTargetsQuery)
	if err != nil {
		return nil, fmt.Errorf("read delta overlay targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var targets []deltaOverlayTarget
	for rows.Next() {
		var target deltaOverlayTarget
		var baseline, unionBase, candidates string
		if err := rows.Scan(&target.scopeID, &target.generationID, &baseline, &unionBase, &candidates, &target.deltaIncremental); err != nil {
			return nil, fmt.Errorf("read delta overlay targets: %w", err)
		}
		if err := json.Unmarshal([]byte(candidates), &target.baseCandidates); err != nil {
			return nil, fmt.Errorf("read delta overlay targets: decode base candidates of %s: %w", target.scopeID, err)
		}
		target.commits = deltachain.CommitsFor(baseline, unionBase)
		targets = append(targets, target)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read delta overlay targets: %w", err)
	}
	return targets, nil
}

type deltaOverlayScopeGenKey struct {
	scopeID      string
	generationID string
}

func (s FactStore) readDeltaOverlayInputs(ctx context.Context, overlays []deltaOverlayCandidates) (map[deltaOverlayScopeGenKey][]facts.Envelope, error) {
	scopeIDs := make([]string, 0, len(overlays))
	generationIDs := make([]string, 0, len(overlays))
	var keys []string
	for _, overlay := range overlays {
		deltaGenIDs := overlay.chainGenIDs[1:]
		if len(deltaGenIDs) == 0 {
			deltaGenIDs = []string{overlay.target.generationID}
		}
		for _, genID := range deltaGenIDs {
			scopeIDs = append(scopeIDs, overlay.target.scopeID)
			generationIDs = append(generationIDs, genID)
		}
		for _, env := range overlay.candidates {
			if key := strings.TrimSpace(env.StableFactKey); key != "" {
				keys = append(keys, key)
			}
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	rows, err := s.database.QueryContext(ctx, deltaOverlayInputsQuery, deltaOverlayQueryExecMode, scopeIDs, generationIDs, keys)
	if err != nil {
		return nil, fmt.Errorf("read delta overlay inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	inputs := make(map[deltaOverlayScopeGenKey][]facts.Envelope, len(generationIDs))
	for rows.Next() {
		env, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, fmt.Errorf("read delta overlay inputs: %w", err)
		}
		key := deltaOverlayScopeGenKey{scopeID: env.ScopeID, generationID: env.GenerationID}
		inputs[key] = append(inputs[key], env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read delta overlay inputs: %w", err)
	}
	return inputs, nil
}

type deltaOverlayTelemetry struct {
	read      string
	subject   string
	spanEvent string
	counter   metric.Int64Counter
}

type deltaOverlayTally struct {
	sink     deltaOverlayTelemetry
	outcomes map[string]int
}

func newDeltaOverlayTally(sink deltaOverlayTelemetry) *deltaOverlayTally {
	return &deltaOverlayTally{sink: sink, outcomes: map[string]int{}}
}

func (s FactStore) recordDeltaOverlay(ctx context.Context, tally *deltaOverlayTally, outcome string) {
	tally.outcomes[outcome]++
	if tally.sink.counter != nil {
		tally.sink.counter.Add(context.WithoutCancel(ctx), 1,
			metric.WithAttributes(telemetry.AttrRead(tally.sink.read), telemetry.AttrOutcome(outcome)))
	}
}

func (s FactStore) recordDeltaOverlayFailure(ctx context.Context, sink deltaOverlayTelemetry) {
	tally := newDeltaOverlayTally(sink)
	s.recordDeltaOverlay(ctx, tally, deltaOverlayResolveFailed)
	s.recordDeltaOverlaySpan(ctx, tally)
}

func (s FactStore) recordDeltaOverlaySpan(ctx context.Context, tally *deltaOverlayTally) {
	if len(tally.outcomes) == 0 {
		return
	}
	attrs := []attribute.KeyValue{attribute.String(telemetry.MetricDimensionRead, tally.sink.read)}
	for _, outcome := range slices.Sorted(maps.Keys(tally.outcomes)) {
		attrs = append(attrs, attribute.Int(outcome, tally.outcomes[outcome]))
	}
	trace.SpanFromContext(ctx).AddEvent(tally.sink.spanEvent, trace.WithAttributes(attrs...))
}

func (s FactStore) warnDeltaOverlay(ctx context.Context, sink deltaOverlayTelemetry, target deltaOverlayTarget, message string) {
	if s.logger == nil {
		return
	}
	s.logger.WarnContext(context.WithoutCancel(ctx), sink.subject+" "+message,
		log.ScopeID(target.scopeID),
		slog.String("generation_id", target.generationID),
		slog.String("delta_baseline_commit_sha", target.commits.Baseline),
		slog.String("delta_union_base_commit_sha", target.commits.UnionBase),
		slog.Bool("chained", target.commits.Chained()),
	)
}
