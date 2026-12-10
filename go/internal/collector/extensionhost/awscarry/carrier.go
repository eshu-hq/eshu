// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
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
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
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
	OutcomeSourceChanged = "source_changed"
	// OutcomeGrantDenied marks a slice whose matching source rows the live
	// producer grants all rejected, so nothing carried for it.
	OutcomeGrantDenied = "grant_denied"
	// OutcomeExpired marks a slice whose carryable source rows were last
	// observed longer ago than the carry bound, so nothing carried for it
	// and its rows retract as they would for a service that answered with
	// nothing.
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
	// carryable row was observed more than MaxAge before Now does not carry.
	// It must be positive; the host validates the operator range.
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
// DecideSlices finds in own. It reads only for an aws claim with at least one
// slice, and returns an empty Result when there is no predecessor or no
// matching source row. Carried rows keep payload, stable key, schema version,
// source reference, observed_at, and tombstone flag; they take a fact id from
// the InternalFromSDKFact formula with the new generation. A row whose
// (kind, stable key) the claim already emitted is skipped: own facts win. A
// row admit rejects is skipped, logged, and counted under OutcomeGrantDenied;
// an admit error fails the carry with a retryable *GrantReadError.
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
	if len(slices) == 0 {
		return Result{}, nil
	}
	if c.tracer != nil {
		var span trace.Span
		ctx, span = c.tracer.Start(ctx, contract.SpanAWSCarryForward, trace.WithAttributes(
			attribute.String("scope_id", item.ScopeID),
			attribute.String("generation_id", item.GenerationID),
			attribute.Int("slice_count", len(slices)),
		))
		defer span.End()
		result, err := c.carry(ctx, item, own, slices, admit)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "aws carry-forward failed")
		} else {
			span.SetAttributes(attribute.Int("carried_fact_count", len(result.Facts)))
		}
		return result, err
	}
	return c.carry(ctx, item, own, slices, admit)
}

func (c *Carrier) carry(
	ctx context.Context, item workflow.WorkItem, own []facts.Envelope, slices []Slice, admit Admit,
) (Result, error) {
	source, err := c.store.ReadCarrySource(ctx, SourceQuery{
		ScopeID:      item.ScopeID,
		GenerationID: item.GenerationID,
		Selectors:    Selectors(),
		Slices:       slices,
		GlobalRegion: GlobalRegion,
	})
	if err != nil {
		return Result{}, &SourceReadError{Err: err}
	}
	if source.GenerationID == "" {
		for _, slice := range slices {
			c.recordSlice(ctx, item, slice, Marker{}, OutcomeNoPredecessor, 0, 0, false)
		}
		return Result{}, nil
	}
	ownIdentity := make(map[string]struct{}, len(own))
	for _, envelope := range own {
		ownIdentity[envelope.FactKind+"\x00"+envelope.StableFactKey] = struct{}{}
	}
	// candidates are the source rows this claim could carry, in reader order:
	// own facts win and rows without a live producer grant are out. The age
	// bound is decided over them per slice, below.
	candidates := make([]StoredFact, 0, len(source.Facts))
	candidatesBySlice := make([]int, len(slices))
	oldestBySlice := make([]time.Time, len(slices))
	deniedBySlice := make([]int, len(slices))
	denied := 0
	for _, stored := range source.Facts {
		identity := stored.FactKind + "\x00" + stored.StableFactKey
		if _, ok := ownIdentity[identity]; ok {
			continue
		}
		if stored.SliceIndex < 0 || stored.SliceIndex >= len(slices) {
			return Result{}, &SourceReadError{Err: errors.New("source row names an unknown slice")}
		}
		if admit != nil {
			allowed, err := admit(stored.FactKind, stored.SchemaVersion)
			if err != nil {
				return Result{}, &GrantReadError{Err: err}
			}
			if !allowed {
				denied++
				deniedBySlice[stored.SliceIndex]++
				continue
			}
		}
		ownIdentity[identity] = struct{}{}
		candidates = append(candidates, stored)
		index := stored.SliceIndex
		candidatesBySlice[index]++
		observed := stored.ObservedAt.UTC()
		if candidatesBySlice[index] == 1 || observed.Before(oldestBySlice[index]) {
			oldestBySlice[index] = observed
		}
	}
	if denied > 0 && c.logger != nil {
		c.logger.WarnContext(ctx, "aws carry-forward skipped rows without a live producer grant",
			slog.String(telemetry.LogKeyScopeID, item.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, item.GenerationID),
			slog.String("source_generation_id", source.GenerationID),
			slog.Int("denied_fact_count", denied))
	}
	// A slice carries all of its candidate rows or none. Expiry is the host
	// clock minus the slice's oldest candidate row: strictly more than the
	// bound expires, exactly the bound carries, and a zero observed_at, whose
	// age cannot be known, expires.
	now := c.now()
	markers := make([]Marker, len(slices))
	expired := make([]bool, len(slices))
	for i, slice := range slices {
		markers[i] = Marker{
			ServiceKind: slice.ServiceKind, Region: slice.Region,
			ErrorClass: slice.ErrorClass, SourceGenerationID: source.GenerationID,
		}
		if candidatesBySlice[i] > 0 {
			markers[i].OldestObservedAt = oldestBySlice[i]
			markers[i].CarriedFacts = candidatesBySlice[i]
			expired[i] = oldestBySlice[i].IsZero() || now.Sub(oldestBySlice[i]) > c.maxAge
		}
	}
	carried := make([]facts.Envelope, 0, len(candidates))
	for _, stored := range candidates {
		if !expired[stored.SliceIndex] {
			carried = append(carried, c.rebind(item, stored))
		}
	}
	kept := make([]Marker, 0, len(markers))
	for i, marker := range markers {
		RecordDeniedFacts(ctx, c.instruments, slices[i].ErrorClass, deniedBySlice[i])
		switch {
		case expired[i]:
			dropped := marker.CarriedFacts
			marker.CarriedFacts = 0
			age, known := sliceAge(now, oldestBySlice[i])
			c.recordSlice(ctx, item, slices[i], marker, OutcomeExpired, dropped, age, known)
		case marker.CarriedFacts > 0:
			age, known := sliceAge(now, oldestBySlice[i])
			c.recordSlice(ctx, item, slices[i], marker, OutcomeCarried, marker.CarriedFacts, age, known)
			kept = append(kept, marker)
		case deniedBySlice[i] > 0:
			c.recordSlice(ctx, item, slices[i], marker, OutcomeGrantDenied, 0, 0, false)
		default:
			c.recordSlice(ctx, item, slices[i], marker, OutcomeNoSourceRows, 0, 0, false)
		}
	}
	if len(carried) == 0 {
		return Result{}, nil
	}
	return Result{
		Facts: carried,
		StateWriter: c.store.VerifySourceWriter(Verification{
			ScopeID:            item.ScopeID,
			GenerationID:       item.GenerationID,
			SourceGenerationID: source.GenerationID,
			Markers:            kept,
		}),
	}, nil
}

// sliceAge returns the age of a slice's oldest carryable row against the host
// clock. A zero observed_at has no knowable age, so it reports known=false and
// the caller records no age. A row observed after the clock (skew) is age 0,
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
