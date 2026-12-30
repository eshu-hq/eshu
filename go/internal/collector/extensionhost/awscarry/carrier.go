// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// Slice outcomes for the eshu_dp_aws_carry_forward_slices_total counter.
const (
	OutcomeCarried       = "carried"
	OutcomeNoPredecessor = "no_predecessor"
	OutcomeNoSourceRows  = "no_source_rows"
	OutcomeSourceChanged = carrycontract.OutcomeSourceChanged
	// OutcomeGrantDenied marks a slice whose matching source rows the live
	// producer grants all rejected, so nothing carried for it.
	OutcomeGrantDenied = "grant_denied"
	// OutcomeExpired marks a slice or posture cut that carried nothing and had
	// a source row last observed longer ago than the carry bound. Such rows
	// retract as they would for a service that answered with nothing.
	OutcomeExpired = "expired"
)

// Carry bound limits. The collector-component-extension host reads the bound
// from ESHU_AWS_CARRY_FORWARD_MAX_AGE and accepts MinMaxAge through
// MaxMaxAge inclusive; DefaultMaxAge applies when it is unset.
const (
	DefaultMaxAge = 72 * time.Hour
	MinMaxAge     = time.Hour
	MaxMaxAge     = 720 * time.Hour
)

// CarrierConfig configures a Carrier.
type CarrierConfig struct {
	// Store reads the source and builds the commit verification writer.
	Store Store
	// ComponentID seeds carried fact ids exactly as the host seeds its own
	// (factenvelope.InternalFromSDKFact).
	ComponentID string
	// Instruments, when set, receives the carry counters.
	Instruments *telemetry.Instruments
	// Logger, when set, receives one record per decided slice.
	Logger *slog.Logger
	// Tracer, when set, wraps each carry that has a slice in a span.
	Tracer trace.Tracer
	// MaxAge bounds how stale carried rows may be: a slice whose oldest
	// carryable row, vulnerability posture rows aside, was observed more than
	// MaxAge before Now carries nothing. Posture rows in a slice that does
	// carry, and in a posture cut, are bounded one by one. It must be
	// positive; the host validates the operator range.
	MaxAge time.Duration
	// Now is the clock the bound is measured against. Nil means time.Now.
	Now func() time.Time
}

// Carrier decides and builds the carried rows for one AWS claim.
type Carrier struct {
	store       Store
	componentID string
	instruments *telemetry.Instruments
	logger      *slog.Logger
	tracer      trace.Tracer
	maxAge      time.Duration
	now         func() time.Time
}

// MaxAge reports the carry bound the carrier enforces.
func (c *Carrier) MaxAge() time.Duration { return c.maxAge }

// Admit reports whether a carried row of factKind at schemaVersion may still
// be emitted by this producer. The host passes the same live producer-grant
// check it applies to the claim's own facts, so a revoked grant stops carry
// as well as emission. A non-nil error means the grants could not be read;
// Carry then fails with *GrantReadError. A nil Admit admits every row.
type Admit func(factKind, schemaVersion string) (bool, error)

// Result is what one claim carries. Facts go into the same commit stream as
// the claim's own facts; StateWriter, when set, must run in the commit
// transaction so the source is re-verified before anything commits.
type Result struct {
	Facts       []facts.Envelope
	StateWriter collector.GenerationStateWriter
}

// NewCarrier validates the configuration.
func NewCarrier(config CarrierConfig) (*Carrier, error) {
	if config.Store == nil {
		return nil, errors.New("aws carry-forward store is required")
	}
	if strings.TrimSpace(config.ComponentID) == "" {
		return nil, errors.New("aws carry-forward component id is required")
	}
	if config.MaxAge <= 0 {
		return nil, errors.New("aws carry-forward max age must be positive")
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	return &Carrier{
		store:       config.Store,
		componentID: strings.TrimSpace(config.ComponentID),
		instruments: config.Instruments,
		logger:      config.Logger,
		tracer:      config.Tracer,
		maxAge:      config.MaxAge,
		now:         now,
	}, nil
}

// Carry returns the predecessor rows the claim must carry for every slice
// DecideSlices finds in own, and the posture rows for every cut read
// DecidePostureCuts finds. It reads only for an aws claim with at least one of
// them, and returns an empty Result when there is no predecessor or no
// matching source row. Carried rows keep payload, stable key, schema version,
// source reference, observed_at, and tombstone flag; they take a fact id from
// the InternalFromSDKFact formula with the new generation. A row whose
// (kind, stable key) the claim already emitted is skipped, as is a posture row
// of a cut whose resource the claim emitted: own facts win. A row admit
// rejects is skipped, logged, and counted under OutcomeGrantDenied; an admit
// error fails the carry with a retryable *GrantReadError.
func (c *Carrier) Carry(ctx context.Context, item workflow.WorkItem, own []facts.Envelope, admit Admit) (Result, error) {
	if c == nil || item.CollectorKind != scope.CollectorAWS {
		return Result{}, nil
	}
	slices, rejected := DecideSlices(own)
	if rejected > 0 && c.logger != nil {
		c.logger.WarnContext(ctx, "aws carry-forward skipped undecodable aws_warning facts",
			slog.String(telemetry.LogKeyScopeID, item.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, item.GenerationID),
			slog.Int("rejected_warning_count", rejected))
	}
	cuts := DecidePostureCuts(item.ScopeID, own, slices)
	if len(slices) == 0 && len(cuts) == 0 {
		return Result{}, nil
	}
	if c.tracer != nil {
		var span trace.Span
		ctx, span = c.tracer.Start(ctx, contract.SpanAWSCarryForward, trace.WithAttributes(
			attribute.String("scope_id", item.ScopeID),
			attribute.String("generation_id", item.GenerationID),
			attribute.Int("slice_count", len(slices)+len(cuts)),
			attribute.Int("posture_cut_count", len(cuts)),
		))
		defer span.End()
		result, err := c.carry(ctx, item, own, slices, cuts, admit)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "aws carry-forward failed")
		} else {
			span.SetAttributes(attribute.Int("carried_fact_count", len(result.Facts)))
		}
		return result, err
	}
	return c.carry(ctx, item, own, slices, cuts, admit)
}

// carry reads the source for the failed slices and for the cut posture reads,
// carries both, and arms one verification writer for the one predecessor.
func (c *Carrier) carry(
	ctx context.Context, item workflow.WorkItem, own []facts.Envelope, slices, cuts []Slice, admit Admit,
) (Result, error) {
	sliceSource, err := c.read(ctx, item, Selectors(), slices)
	if err != nil {
		return Result{}, err
	}
	cutSource, err := c.read(ctx, item, postureSelectors(), cuts)
	if err != nil {
		return Result{}, err
	}
	// The commit verifies one predecessor, so both reads must name the same one.
	if len(slices) > 0 && len(cuts) > 0 && sliceSource.GenerationID != cutSource.GenerationID {
		for _, decided := range [][]Slice{slices, cuts} {
			for _, slice := range decided {
				RecordSliceOutcome(ctx, c.instruments, slice.ErrorClass, OutcomeSourceChanged, 0)
			}
		}
		return Result{}, &SourceChangedError{
			ScopeID: item.ScopeID, GenerationID: item.GenerationID, SourceGenerationID: sliceSource.GenerationID,
		}
	}
	taken := make(map[string]struct{}, len(own))
	for _, envelope := range own {
		taken[envelope.FactKind+"\x00"+envelope.StableFactKey] = struct{}{}
	}
	carried, markers, err := c.carrySlices(ctx, item, sliceSource, slices, taken, admit)
	if err != nil {
		return Result{}, err
	}
	rows, cutMarkers, err := c.carryCuts(ctx, item, cutSource, cuts, taken, emittedPostures(own), admit)
	if err != nil {
		return Result{}, err
	}
	carried, markers = append(carried, rows...), append(markers, cutMarkers...)
	if len(carried) == 0 {
		return Result{}, nil
	}
	return Result{
		Facts: carried,
		StateWriter: c.store.VerifySourceWriter(Verification{
			ScopeID:            item.ScopeID,
			GenerationID:       item.GenerationID,
			SourceGenerationID: cmp.Or(sliceSource.GenerationID, cutSource.GenerationID),
			Markers:            markers,
		}),
	}, nil
}

// read returns the source for slices, or an empty Source without reading when
// there are none.
func (c *Carrier) read(
	ctx context.Context, item workflow.WorkItem, selectors []KindSelector, slices []Slice,
) (Source, error) {
	if len(slices) == 0 {
		return Source{}, nil
	}
	source, err := c.store.ReadCarrySource(ctx, SourceQuery{
		ScopeID:      item.ScopeID,
		GenerationID: item.GenerationID,
		Selectors:    selectors,
		Slices:       slices,
		GlobalRegion: GlobalRegion,
	})
	if err != nil {
		return Source{}, &SourceReadError{Err: err}
	}
	return source, nil
}

// carrySlices returns the rows to carry for the whole-service slices, with one
// marker per slice that carried. It extends taken with every candidate row.
func (c *Carrier) carrySlices(
	ctx context.Context, item workflow.WorkItem, source Source, slices []Slice,
	taken map[string]struct{}, admit Admit,
) ([]facts.Envelope, []Marker, error) {
	now := c.now()
	if source.GenerationID == "" {
		for _, slice := range slices {
			c.recordDecision(ctx, item, slice, Marker{}, rowTally{}, now)
		}
		return nil, nil, nil
	}
	// candidates are the source rows this claim could carry, in reader order:
	// rows it already holds and rows without a live producer grant are out.
	// A slice's candidates other than posture rows are its group, which alone
	// gives the slice its age.
	candidates := make([]StoredFact, 0, len(source.Facts))
	groupSize := make([]int, len(slices))
	groupOldest := make([]time.Time, len(slices))
	tallies := make([]rowTally, len(slices))
	denied := 0
	for _, stored := range source.Facts {
		identity := stored.FactKind + "\x00" + stored.StableFactKey
		if _, ok := taken[identity]; ok {
			continue
		}
		index := stored.SliceIndex
		if index < 0 || index >= len(slices) {
			return nil, nil, &SourceReadError{Err: errors.New("source row names an unknown slice")}
		}
		if admit != nil {
			allowed, err := admit(stored.FactKind, stored.SchemaVersion)
			if err != nil {
				return nil, nil, &GrantReadError{Err: err}
			}
			if !allowed {
				denied++
				tallies[index].denied++
				continue
			}
		}
		taken[identity] = struct{}{}
		candidates = append(candidates, stored)
		if stored.FactKind == cloud.ResourceVulnerabilityPostureFactKind {
			continue
		}
		groupSize[index]++
		observed := stored.ObservedAt.UTC()
		if groupSize[index] == 1 || observed.Before(groupOldest[index]) {
			groupOldest[index] = observed
		}
	}
	c.warnDenied(ctx, item, source.GenerationID, denied)
	// A group carries or expires together, by its oldest row, and an expired
	// slice carries nothing. In a live slice each posture row keeps its own
	// bound, because a cut posture read can leave one row much older than the
	// rest of its service.
	expired := make([]bool, len(slices))
	for i := range slices {
		expired[i] = groupSize[i] > 0 && outlived(groupOldest[i], now, c.maxAge)
	}
	carried := make([]facts.Envelope, 0, len(candidates))
	for _, stored := range candidates {
		index, observed := stored.SliceIndex, stored.ObservedAt.UTC()
		stale := expired[index] || (stored.FactKind == cloud.ResourceVulnerabilityPostureFactKind &&
			outlived(observed, now, c.maxAge))
		tallies[index].add(observed, stale)
		if !stale {
			carried = append(carried, c.rebind(item, stored))
		}
	}
	kept := make([]Marker, 0, len(slices))
	for i, slice := range slices {
		if expired[i] {
			// The row that expired the slice gives its age, which is unknown
			// when that row has no observed_at.
			tallies[i].oldestExpired = groupOldest[i]
		}
		marker := Marker{
			ServiceKind: slice.ServiceKind, Region: slice.Region, ErrorClass: slice.ErrorClass,
			SourceGenerationID: source.GenerationID, CarriedFacts: tallies[i].carried,
			OldestObservedAt: tallies[i].oldestCarried, SoleLoader: slice.SoleLoader,
		}
		c.recordDecision(ctx, item, slice, marker, tallies[i], now)
		if marker.CarriedFacts > 0 {
			kept = append(kept, marker)
		}
	}
	return carried, kept, nil
}

// warnDenied logs how many source rows the live producer grants rejected.
func (c *Carrier) warnDenied(ctx context.Context, item workflow.WorkItem, sourceGenerationID string, denied int) {
	if denied == 0 || c.logger == nil {
		return
	}
	c.logger.WarnContext(ctx, "aws carry-forward skipped rows without a live producer grant",
		slog.String(telemetry.LogKeyScopeID, item.ScopeID),
		slog.String(telemetry.LogKeyGenerationID, item.GenerationID),
		slog.String("source_generation_id", sourceGenerationID),
		slog.Int("denied_fact_count", denied))
}

// sliceAge returns the age of an observed_at against the host clock. A zero
// observed_at has no knowable age, so it reports known=false and the caller
// records no age. A row observed after the clock (skew) is age 0,
// never negative.
func sliceAge(now, oldest time.Time) (age time.Duration, known bool) {
	if oldest.IsZero() {
		return 0, false
	}
	return max(now.Sub(oldest), 0), true
}

// rebind maps one stored row into the new generation through the same
// adapter the host uses for its own facts, so the fact id formula cannot
// drift from InternalFromSDKFact.
func (c *Carrier) rebind(item workflow.WorkItem, stored StoredFact) facts.Envelope {
	return factenvelope.InternalFromSDKFact(sdkcollector.Fact{
		Kind:             stored.FactKind,
		SchemaVersion:    stored.SchemaVersion,
		StableKey:        stored.StableFactKey,
		SourceConfidence: sdkcollector.SourceConfidence(stored.SourceConfidence),
		ObservedAt:       stored.ObservedAt,
		Tombstone:        stored.IsTombstone,
		Payload:          stored.Payload,
		SourceRef: sdkcollector.SourceRef{
			SourceSystem: stored.SourceSystem,
			FactKey:      stored.SourceFactKey,
			URI:          stored.SourceURI,
			RecordID:     stored.SourceRecordID,
		},
	}, factenvelope.InternalEnvelopeOptions{
		ComponentID:   c.componentID,
		ScopeID:       item.ScopeID,
		GenerationID:  item.GenerationID,
		CollectorKind: string(item.CollectorKind),
		FencingToken:  item.CurrentFencingToken,
	})
}
