// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// storedFrom is the row the carry reader returns, matched to the first slice,
// for a fact the previous generation holds.
func storedFrom(envelope facts.Envelope) StoredFact {
	return StoredFact{
		SliceIndex: 0, FactKind: envelope.FactKind, StableFactKey: envelope.StableFactKey,
		SchemaVersion: envelope.SchemaVersion, SourceConfidence: envelope.SourceConfidence,
		SourceSystem: envelope.SourceRef.SourceSystem, SourceFactKey: envelope.SourceRef.FactKey,
		SourceURI: envelope.SourceRef.SourceURI, SourceRecordID: envelope.SourceRef.SourceRecordID,
		ObservedAt: envelope.ObservedAt, IsTombstone: envelope.IsTombstone, Payload: envelope.Payload,
	}
}

// throttledInspector2 is a claim whose Inspector2 loader failed transiently, so
// the whole service carries as one slice.
func throttledInspector2(t *testing.T) []facts.Envelope {
	t.Helper()
	return []facts.Envelope{warningFact(t, "inspector2", postureRegion,
		awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed")}
}

func carriedKeys(carried []facts.Envelope) []string {
	var keys []string
	for _, envelope := range carried {
		keys = append(keys, envelope.StableFactKey)
	}
	return keys
}

// TestCarryPostureRowCarriedByACutDoesNotExpireItsService chains two claims of
// eshu-hq/eshu#12540. The first cuts its posture read and carries a row close
// to the age bound. The second, an hour later, fails to load Inspector2 at all.
// The service's fresh finding, resource, and posture row still carry; only the
// old posture row, now past the bound, drops.
func TestCarryPostureRowCarriedByACutDoesNotExpireItsService(t *testing.T) {
	t.Parallel()
	firstClaim := expiryNow.Add(-time.Hour)
	cutStore := &fakeStore{source: Source{GenerationID: "gen-0", Facts: []StoredFact{
		priorPosture("i-old", firstClaim.Add(-testMaxAge+30*time.Minute)),
	}}}
	firstCarrier, err := NewCarrier(CarrierConfig{
		Store: cutStore, ComponentID: testComponentID, MaxAge: testMaxAge,
		Now: func() time.Time { return firstClaim },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	first, err := firstCarrier.Carry(context.Background(), testItem(), []facts.Envelope{
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}, nil)
	if err != nil || len(first.Facts) != 1 {
		t.Fatalf("first claim Carry() = %d facts, error %v; want the old posture row", len(first.Facts), err)
	}

	rows := append(serviceRows("inspector2", 0, firstClaim), priorPosture("i-fresh", firstClaim), storedFrom(first.Facts[0]))
	store := &fakeStore{source: Source{GenerationID: "gen-1", Facts: rows}}
	result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(
		context.Background(), testItem(), throttledInspector2(t), nil)
	if err != nil {
		t.Fatalf("second claim Carry() error = %v", err)
	}
	want := []string{"inspector2-finding", "inspector2-resource", "posture-i-fresh"}
	if got := carriedKeys(result.Facts); !reflect.DeepEqual(got, want) {
		t.Fatalf("second claim carried %v, want %v", got, want)
	}
	if len(store.verifications) != 1 || len(store.verifications[0].Markers) != 1 {
		t.Fatalf("verifications = %+v, want one slice marker", store.verifications)
	}
	marker := store.verifications[0].Markers[0]
	if marker.CarriedFacts != 3 || !marker.OldestObservedAt.Equal(firstClaim) || marker.Effect != "" {
		t.Fatalf("marker = %+v, want 3 carried rows, oldest at the first claim, no effect", marker)
	}
}

// TestCarrySliceBoundsPostureRowsByTheirOwnAge pins the per-row bound inside a
// whole-service slice. The slice's other rows still carry or expire together,
// and an expired slice carries nothing.
func TestCarrySliceBoundsPostureRowsByTheirOwnAge(t *testing.T) {
	t.Parallel()
	fresh := expiryNow.Add(-time.Hour)
	stale := expiryNow.Add(-testMaxAge - time.Hour)
	cases := map[string]struct {
		rows []StoredFact
		want []string
	}{
		"stale posture row drops alone": {
			rows: append(serviceRows("inspector2", 0, fresh), priorPosture("i-stale", stale), priorPosture("i-b", fresh)),
			want: []string{"inspector2-finding", "inspector2-resource", "posture-i-b"},
		},
		"posture row at the bound carries": {
			rows: append(serviceRows("inspector2", 0, fresh), priorPosture("i-bound", expiryNow.Add(-testMaxAge))),
			want: []string{"inspector2-finding", "inspector2-resource", "posture-i-bound"},
		},
		"posture row with no observed_at drops alone": {
			rows: append(serviceRows("inspector2", 0, fresh), priorPosture("i-unknown", time.Time{})),
			want: []string{"inspector2-finding", "inspector2-resource"},
		},
		"posture rows only": {
			rows: []StoredFact{priorPosture("i-stale", stale), priorPosture("i-b", fresh)},
			want: []string{"posture-i-b"},
		},
		"expired service takes its fresh posture rows with it": {
			rows: append(serviceRows("inspector2", 0, stale), priorPosture("i-b", fresh)),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: tc.rows}}
			result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(
				context.Background(), testItem(), throttledInspector2(t), nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if got := carriedKeys(result.Facts); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("carried %v, want %v", got, tc.want)
			}
		})
	}
}

// TestCarrySliceSignalsCountExpiredPostureRowsApart proves a slice that
// carried while a posture row expired counts once as carried, counts and ages
// the expired row apart, and logs how many rows expired.
func TestCarrySliceSignalsCountExpiredPostureRowsApart(t *testing.T) {
	t.Parallel()
	reader, inst := postureInstruments(t)
	var buf bytes.Buffer
	rows := append(serviceRows("inspector2", 0, expiryNow.Add(-time.Hour)),
		priorPosture("i-stale", expiryNow.Add(-100*time.Hour)))
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: rows}}
	_, err := expiryCarrier(t, store, testMaxAge, inst, slog.New(slog.NewJSONHandler(&buf, nil))).
		Carry(context.Background(), testItem(), throttledInspector2(t), nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	for outcome, want := range map[string]int64{OutcomeCarried: 1, OutcomeExpired: 0} {
		if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_slices_total", outcome); got != want {
			t.Fatalf("slices_total{%s} = %d, want %d", outcome, got, want)
		}
	}
	for outcome, want := range map[string]int64{OutcomeCarried: 2, OutcomeExpired: 1} {
		if got := carryCounter(t, reader, "eshu_dp_aws_carry_forward_facts_total", outcome); got != want {
			t.Fatalf("facts_total{%s} = %d, want %d", outcome, got, want)
		}
	}
	for outcome, age := range map[string]time.Duration{OutcomeCarried: time.Hour, OutcomeExpired: 100 * time.Hour} {
		count, sum, ok := carryHistogram(t, reader, outcome, awsv1.ErrorClassThrottled)
		if !ok || count != 1 || sum != age.Seconds() {
			t.Fatalf("age{%s} = count %d sum %v found %v, want one %v observation", outcome, count, sum, ok, age)
		}
	}
	record := sliceLog(t, &buf)
	for key, want := range map[string]any{
		"outcome": OutcomeCarried, "carried_fact_count": float64(2), "expired_fact_count": float64(1),
		"carried_age_seconds": time.Hour.Seconds(), "max_age_seconds": testMaxAge.Seconds(),
	} {
		if record[key] != want {
			t.Fatalf("slice log %s = %v, want %v (record %v)", key, record[key], want, record)
		}
	}
	if _, present := record["effect"]; present {
		t.Fatalf("slice log = %v, want no effect on a whole-service slice", record)
	}
}
