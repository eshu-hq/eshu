// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

type fakeStore struct {
	source        Source
	readErr       error
	queries       []SourceQuery
	verifications []Verification
}

func (f *fakeStore) ReadCarrySource(_ context.Context, query SourceQuery) (Source, error) {
	f.queries = append(f.queries, query)
	return f.source, f.readErr
}

func (f *fakeStore) VerifySourceWriter(v Verification) collector.GenerationStateWriter {
	f.verifications = append(f.verifications, v)
	return func(context.Context, collector.CommitExecutor) error { return nil }
}

func testItem() workflow.WorkItem {
	return workflow.WorkItem{
		WorkItemID: "wi-1", ScopeID: testScopeID, GenerationID: testGeneration,
		CollectorKind: scope.CollectorAWS, CurrentFencingToken: 7,
	}
}

func newTestCarrier(t *testing.T, store Store) *Carrier {
	t.Helper()
	carrier, err := NewCarrier(CarrierConfig{
		Store: store, ComponentID: testComponentID, MaxAge: testMaxAge, Now: func() time.Time { return testObservedAt },
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	return carrier
}

func TestCarryWithoutTransientWarningReadsNothing(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), []facts.Envelope{
		resourceFact("ec2", "us-east-1", "i-1"),
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassAccessDenied, "loader-failed"),
	}, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 0 || result.StateWriter != nil || len(store.queries) != 0 {
		t.Fatalf("Carry() = %+v queries %d, want nothing", result, len(store.queries))
	}
}

func TestCarrySkipsNonAWSClaims(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	item := testItem()
	item.CollectorKind = scope.CollectorKind("gcp")
	result, err := newTestCarrier(t, store).Carry(context.Background(), item, []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}, nil)
	if err != nil || len(result.Facts) != 0 || len(store.queries) != 0 {
		t.Fatalf("Carry() = %+v, %v queries %d, want nothing for a non-aws claim", result, err, len(store.queries))
	}
}

func TestCarryWithoutPredecessorCarriesNothing(t *testing.T) {
	t.Parallel()
	store := &fakeStore{}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() = %+v, want no carry without a predecessor", result)
	}
	if len(store.queries) != 1 {
		t.Fatalf("queries = %d, want 1", len(store.queries))
	}
	query := store.queries[0]
	if query.ScopeID != testScopeID || query.GenerationID != testGeneration || query.GlobalRegion != GlobalRegion {
		t.Fatalf("query identity = %+v", query)
	}
	if !reflect.DeepEqual(query.Selectors, Selectors()) {
		t.Fatalf("query selectors = %+v, want Selectors()", query.Selectors)
	}
}

func TestCarryRebindsStoredRowsToTheNewGeneration(t *testing.T) {
	t.Parallel()
	older := testObservedAt.Add(-48 * time.Hour)
	stored := []StoredFact{
		{
			SliceIndex: 0, FactKind: "cloud_security_finding", StableFactKey: "gd-1", SchemaVersion: "1.0.0",
			SourceConfidence: "reported", SourceSystem: "aws", SourceFactKey: "gd-1", SourceURI: "aws://finding",
			SourceRecordID: "gd-1", ObservedAt: older, IsTombstone: false,
			Payload: map[string]any{"source_service": "guardduty", "region": "us-east-1", "finding_uid": "gd-1"},
		},
		{
			SliceIndex: 0, FactKind: "aws_resource", StableFactKey: "detector-1", SchemaVersion: "1.0.0",
			SourceConfidence: "reported", SourceSystem: "aws", SourceFactKey: "detector-1",
			ObservedAt: testObservedAt.Add(-time.Hour), IsTombstone: true,
			Payload: map[string]any{"service_kind": "guardduty", "region": "aws-global"},
		},
		{
			// Same identity as an own fact: own always wins.
			SliceIndex: 0, FactKind: "aws_resource", StableFactKey: "shared-key", SchemaVersion: "1.0.0",
			SourceConfidence: "reported", SourceSystem: "aws", SourceFactKey: "shared-key", ObservedAt: older,
			Payload: map[string]any{"service_kind": "guardduty", "region": "us-east-1"},
		},
	}
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: stored}}
	own := []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		resourceFact("ec2", "us-east-1", "shared-key"),
	}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 2 {
		t.Fatalf("carried %d facts, want 2: %+v", len(result.Facts), result.Facts)
	}
	finding := result.Facts[0]
	if finding.GenerationID != testGeneration || finding.ScopeID != testScopeID || finding.FencingToken != 7 {
		t.Fatalf("carried identity = %+v", finding)
	}
	wantID := facts.StableID("CollectorExtensionFact", map[string]any{
		"component_id": testComponentID, "fact_kind": "cloud_security_finding",
		"generation_id": testGeneration, "scope_id": testScopeID, "stable_fact_key": "gd-1",
	})
	if finding.FactID != wantID {
		t.Fatalf("FactID = %q, want InternalFromSDKFact formula %q", finding.FactID, wantID)
	}
	if !finding.ObservedAt.Equal(older) || finding.StableFactKey != "gd-1" || finding.SchemaVersion != "1.0.0" ||
		finding.SourceRef.SourceURI != "aws://finding" || finding.SourceRef.SourceRecordID != "gd-1" ||
		finding.SourceRef.FactKey != "gd-1" || finding.SourceRef.SourceSystem != "aws" || finding.CollectorKind != "aws" {
		t.Fatalf("carried row lost a preserved column: %+v", finding)
	}
	if !reflect.DeepEqual(finding.Payload, stored[0].Payload) {
		t.Fatalf("payload = %+v, want %+v", finding.Payload, stored[0].Payload)
	}
	if !result.Facts[1].IsTombstone {
		t.Fatal("carried tombstone flag was not preserved")
	}
	if result.StateWriter == nil || len(store.verifications) != 1 {
		t.Fatalf("writer = %v verifications = %d, want one verification", result.StateWriter, len(store.verifications))
	}
	verification := store.verifications[0]
	want := Verification{
		ScopeID: testScopeID, GenerationID: testGeneration, SourceGenerationID: "gen-old",
		Markers: []Marker{{
			ServiceKind: "guardduty", Region: "us-east-1", ErrorClass: awsv1.ErrorClassThrottled,
			SourceGenerationID: "gen-old", CarriedFacts: 2, OldestObservedAt: older,
		}},
	}
	if !reflect.DeepEqual(verification, want) {
		t.Fatalf("verification = %+v, want %+v", verification, want)
	}
}

// TestCarrySkipsRowsTheAdmitterDenies proves a carried row still needs a
// live producer grant: a denied kind is not carried and not counted, and
// the admitted kind is.
func TestCarrySkipsRowsTheAdmitterDenies(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		{
			SliceIndex: 0, FactKind: "cloud_security_finding", StableFactKey: "gd-1", SchemaVersion: "1.0.0",
			ObservedAt: testObservedAt, Payload: map[string]any{"source_service": "guardduty", "region": "us-east-1"},
		},
		{
			SliceIndex: 0, FactKind: "aws_resource", StableFactKey: "detector-1", SchemaVersion: "1.0.0",
			ObservedAt: testObservedAt, Payload: map[string]any{"service_kind": "guardduty", "region": "us-east-1"},
		},
	}}}
	var asked []string
	admit := func(kind, schemaVersion string) (bool, error) {
		asked = append(asked, kind+"@"+schemaVersion)
		return kind != "cloud_security_finding", nil
	}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}, admit)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 1 || result.Facts[0].FactKind != "aws_resource" {
		t.Fatalf("carried %+v, want only the admitted aws_resource row", result.Facts)
	}
	if len(asked) != 2 || asked[0] != "cloud_security_finding@1.0.0" {
		t.Fatalf("admitter asked %v, want both rows with their schema versions", asked)
	}
	if got := store.verifications[0].Markers[0].CarriedFacts; got != 1 {
		t.Fatalf("marker carried facts = %d, want 1", got)
	}
}

func TestCarryEmptySourceSliceCarriesNothing(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old"}}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}, nil)
	if err != nil || len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() = %+v, %v, want nothing for an empty source slice", result, err)
	}
}

func TestCarryReadErrorIsRetryableAndTyped(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection reset")
	store := &fakeStore{readErr: cause}
	_, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), []facts.Envelope{
		warningFact(t, "guardduty", "us-east-1", awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
	}, nil)
	if !errors.Is(err, cause) {
		t.Fatalf("Carry() error = %v, want wrapped cause", err)
	}
	var readErr *SourceReadError
	if !errors.As(err, &readErr) || readErr.FailureClass() != FailureClassSourceRead || readErr.TerminalFailure() {
		t.Fatalf("Carry() error = %#v, want retryable *SourceReadError", err)
	}
}

func TestNewCarrierRequiresStoreAndComponent(t *testing.T) {
	t.Parallel()
	if _, err := NewCarrier(CarrierConfig{ComponentID: testComponentID, MaxAge: testMaxAge}); err == nil {
		t.Fatal("NewCarrier() without store succeeded")
	}
	if _, err := NewCarrier(CarrierConfig{Store: &fakeStore{}, MaxAge: testMaxAge}); err == nil {
		t.Fatal("NewCarrier() without component id succeeded")
	}
	for _, maxAge := range []time.Duration{0, -time.Hour} {
		if _, err := NewCarrier(CarrierConfig{Store: &fakeStore{}, ComponentID: testComponentID, MaxAge: maxAge}); err == nil {
			t.Fatalf("NewCarrier() with max age %v succeeded; the bound cannot be disabled", maxAge)
		}
	}
}

func TestSourceChangedErrorIsRetryableAndClassified(t *testing.T) {
	t.Parallel()
	err := error(&SourceChangedError{ScopeID: "s", GenerationID: "g", SourceGenerationID: "old"})
	if !errors.Is(err, ErrSourceChanged) {
		t.Fatal("SourceChangedError does not match ErrSourceChanged")
	}
	var changed *SourceChangedError
	if !errors.As(err, &changed) || changed.FailureClass() != FailureClassSourceChanged || changed.TerminalFailure() {
		t.Fatalf("SourceChangedError classification = %#v", err)
	}
}
