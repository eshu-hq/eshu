// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
)

const (
	postureRegion = "us-east-1"
	postureAcct   = "123456789012"
)

// postureWarning is the warning a posture read cut at the claim deadline
// emits: loader_failed with effect posture-truncated.
func postureWarning(t *testing.T, service, region, errorClass string) facts.Envelope {
	t.Helper()
	return warningFact(t, service, region, awsv1.WarningKindLoaderFailed, errorClass, cloud.AWSWarningEffectPostureTruncated)
}

// postureScanStatus is the scan_status a collector reports for a row: TRUNCATED
// on a cut read, ACTIVE otherwise.
func postureScanStatus(truncated bool) string {
	if truncated {
		return "TRUNCATED"
	}
	return "ACTIVE"
}

// posturePayload is one resource's posture payload for service in region.
func posturePayload(service, region, resourceID string, truncated bool) map[string]any {
	return map[string]any{
		"provider": "aws", "source_service": service, "account_id": postureAcct, "region": region,
		"resource_type": "aws_ec2_instance", "resource_id": resourceID,
		"scan_status": postureScanStatus(truncated), "truncated": truncated,
	}
}

// ownPosture builds a posture fact the claim emitted itself.
func ownPosture(stableKey, resourceID string, payload map[string]any) facts.Envelope {
	if payload == nil {
		payload = posturePayload("inspector2", postureRegion, resourceID, true)
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0", StableKey: stableKey,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: stableKey, RecordID: resourceID},
		Payload:   payload,
	})
}

// priorPosture is a posture row of the predecessor generation, matched to the
// first cut.
func priorPosture(resourceID string, observedAt time.Time) StoredFact {
	return StoredFact{
		SliceIndex: 0, FactKind: cloud.ResourceVulnerabilityPostureFactKind,
		StableFactKey: "posture-" + resourceID, SchemaVersion: "1.0.0", SourceConfidence: "reported",
		SourceSystem: "aws", SourceFactKey: "posture-" + resourceID, SourceRecordID: resourceID,
		ObservedAt: observedAt, Payload: posturePayload("inspector2", postureRegion, resourceID, false),
	}
}

func resourceIDs(carried []facts.Envelope) []string {
	ids := make([]string, 0, len(carried))
	for _, envelope := range carried {
		id, _ := envelope.Payload["resource_id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestDecidePostureCutsReadsPostureTruncatedWarnings(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		postureWarning(t, "inspector2", "us-west-2", awsv1.ErrorClassNetworkTimeout),
		postureWarning(t, "inspector2", "us-east-1", awsv1.ErrorClassLoaderError),
		// Two cut warnings for one region keep the lexically smallest class,
		// so the marker never depends on fact order.
		postureWarning(t, "inspector2", "us-east-1", awsv1.ErrorClassAccessDenied),
	}
	got := DecidePostureCuts(testScopeID, own, nil)
	want := []Slice{
		{ServiceKind: "inspector2", Region: "us-east-1", ErrorClass: awsv1.ErrorClassAccessDenied},
		{ServiceKind: "inspector2", Region: "us-west-2", ErrorClass: awsv1.ErrorClassNetworkTimeout},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecidePostureCuts() = %+v, want %+v", got, want)
	}
}

func TestDecidePostureCutsIgnoresOtherWarnings(t *testing.T) {
	t.Parallel()
	tombstoned := postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)
	tombstoned.IsTombstone = true
	cases := map[string]facts.Envelope{
		"whole-service failure": warningFact(t, "inspector2", postureRegion, awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "loader-failed"),
		"pagination cap":        warningFact(t, "inspector2", postureRegion, awsv1.WarningKindLoaderFailed, awsv1.ErrorClassNetworkTimeout, "pagination-cap-truncated"),
		"another warning kind":  warningFact(t, "inspector2", postureRegion, awsv1.WarningKindPermissionDenied, awsv1.ErrorClassNetworkTimeout, cloud.AWSWarningEffectPostureTruncated),
		"no service":            postureWarning(t, "", postureRegion, awsv1.ErrorClassNetworkTimeout),
		"tombstoned":            tombstoned,
	}
	for name, warning := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := DecidePostureCuts(testScopeID, []facts.Envelope{warning}, nil); len(got) != 0 {
				t.Fatalf("DecidePostureCuts() = %+v, want none", got)
			}
		})
	}
	// A whole-service slice already carries every kind of that service and
	// region, posture rows included, so it supersedes a cut there.
	failed := []Slice{{ServiceKind: "inspector2", Region: postureRegion, ErrorClass: awsv1.ErrorClassThrottled}}
	got := DecidePostureCuts(testScopeID, []facts.Envelope{
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
		postureWarning(t, "inspector2", "us-west-2", awsv1.ErrorClassNetworkTimeout),
	}, failed)
	want := []Slice{{ServiceKind: "inspector2", Region: "us-west-2", ErrorClass: awsv1.ErrorClassNetworkTimeout}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DecidePostureCuts() with a failed slice = %+v, want %+v", got, want)
	}
}

// TestDecidePostureCutsSkipsWarningsTheReducerQuarantines pins the carrier to
// the finding reducer's warning filter: a cut warning for another account, or
// for a service the scope's dedicated slice does not cover, is quarantined or
// skipped there, so it must not carry posture rows here either.
func TestDecidePostureCutsSkipsWarningsTheReducerQuarantines(t *testing.T) {
	t.Parallel()
	otherAccount := postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)
	otherAccount.Payload["account_id"] = "210987654321"
	cases := []struct {
		name    string
		scopeID string
		warning facts.Envelope
	}{
		{name: "another account", scopeID: testScopeID, warning: otherAccount},
		{
			name: "another service slice", scopeID: "aws:123456789012:us-east-1:guardduty",
			warning: postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
		},
		{
			name: "a non-service slice", scopeID: "aws:123456789012:us-east-1:org",
			warning: postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := DecidePostureCuts(tc.scopeID, []facts.Envelope{tc.warning}, nil); len(got) != 0 {
				t.Fatalf("DecidePostureCuts(%q) = %+v, want none", tc.scopeID, got)
			}
		})
	}
	// The same warning counts on its own account, on the inspector2 slice
	// however it is spelled, and on an unsliced or unparsed scope, where the
	// reducer skips the checks. The reducer trims the warning's account and
	// maps the legacy inspector token, so a padded account and that token count.
	want := []Slice{{ServiceKind: "inspector2", Region: postureRegion, ErrorClass: awsv1.ErrorClassNetworkTimeout}}
	paddedLegacy := postureWarning(t, "inspector", postureRegion, awsv1.ErrorClassNetworkTimeout)
	paddedLegacy.Payload["account_id"] = " 123456789012 "
	for _, scopeID := range []string{
		testScopeID, "aws:123456789012:us-east-1:inspector2", "aws:123456789012:us-east-1:Inspector",
		"aws:123456789012:us-east-1", "not-an-aws-scope",
	} {
		for name, warning := range map[string]facts.Envelope{
			"canonical":     postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
			"padded legacy": paddedLegacy,
		} {
			got := DecidePostureCuts(scopeID, []facts.Envelope{warning}, nil)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("DecidePostureCuts(%q, %s) = %+v, want %+v", scopeID, name, got, want)
			}
		}
	}
}

// TestDecideSlicesIgnoresPostureTruncatedWarning pins that a cut posture read
// never enters the whole-service carry, even when the claim has no inspector2
// fact of its own and the error class is transient.
func TestDecideSlicesIgnoresPostureTruncatedWarning(t *testing.T) {
	t.Parallel()
	for _, class := range []string{awsv1.ErrorClassNetworkTimeout, awsv1.ErrorClassThrottled} {
		got, rejected := DecideSlices([]facts.Envelope{postureWarning(t, "inspector2", postureRegion, class)})
		if len(got) != 0 || rejected != 0 {
			t.Fatalf("DecideSlices(posture-truncated %s) = %+v rejected=%d, want none", class, got, rejected)
		}
	}
}

// TestCarryPostureCutCarriesRowsTheClaimDidNotReEmit is the #12540 core case:
// a cut read re-emits one resource; the other prior posture rows carry, and
// the re-emitted resource takes the fresh row.
func TestCarryPostureCutCarriesRowsTheClaimDidNotReEmit(t *testing.T) {
	t.Parallel()
	observed := testObservedAt.Add(-time.Hour)
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		priorPosture("i-a", observed), priorPosture("i-b", observed.Add(-time.Hour)), priorPosture("i-c", observed),
	}}}
	own := []facts.Envelope{
		ownPosture("posture-i-a", "i-a", nil),
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if got := resourceIDs(result.Facts); !reflect.DeepEqual(got, []string{"i-b", "i-c"}) {
		t.Fatalf("carried resources = %v, want [i-b i-c] (the re-emitted i-a keeps its fresh row)", got)
	}
	carried := result.Facts[0]
	if carried.GenerationID != testGeneration || carried.FactKind != cloud.ResourceVulnerabilityPostureFactKind ||
		!carried.ObservedAt.Equal(observed.Add(-time.Hour)) || carried.Payload["truncated"] != false {
		t.Fatalf("carried row = %+v, want the prior payload and observed_at in the new generation", carried)
	}
	if len(store.queries) != 1 {
		t.Fatalf("source reads = %d, want 1", len(store.queries))
	}
	query := store.queries[0]
	wantSelectors := []KindSelector{{
		FactKind: cloud.ResourceVulnerabilityPostureFactKind, ServiceKeyField: string(ServiceKeySourceService),
	}}
	wantSlices := []Slice{{ServiceKind: "inspector2", Region: postureRegion, ErrorClass: awsv1.ErrorClassNetworkTimeout}}
	if !reflect.DeepEqual(query.Selectors, wantSelectors) || !reflect.DeepEqual(query.Slices, wantSlices) {
		t.Fatalf("query = %+v, want posture rows only for the cut region", query)
	}
	want := []Verification{{
		ScopeID: testScopeID, GenerationID: testGeneration, SourceGenerationID: "gen-old",
		Markers: []Marker{{
			ServiceKind: "inspector2", Region: postureRegion, ErrorClass: awsv1.ErrorClassNetworkTimeout,
			SourceGenerationID: "gen-old", CarriedFacts: 2, OldestObservedAt: observed.Add(-time.Hour),
			Effect: cloud.AWSWarningEffectPostureTruncated,
		}},
	}}
	if result.StateWriter == nil || !reflect.DeepEqual(store.verifications, want) {
		t.Fatalf("verifications = %+v (writer %v), want %+v", store.verifications, result.StateWriter != nil, want)
	}
}

// TestCarryPostureCutOwnRowsWinByPostureIdentity proves a re-emitted resource
// is recognised by the posture identity the reducer keys on, not only by the
// stable key, so a stale prior row can never override a fresh one.
func TestCarryPostureCutOwnRowsWinByPostureIdentity(t *testing.T) {
	t.Parallel()
	spelled := posturePayload("inspector2", postureRegion, " i-a ", true)
	spelled["provider"], spelled["source_service"], spelled["region"] = "AWS", "Inspector2", "US-EAST-1"
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		priorPosture("i-a", testObservedAt), priorPosture("i-b", testObservedAt),
	}}}
	own := []facts.Envelope{
		ownPosture("another-stable-key", "i-a", spelled),
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if got := resourceIDs(result.Facts); !reflect.DeepEqual(got, []string{"i-b"}) {
		t.Fatalf("carried resources = %v, want [i-b]; the own i-a row must win", got)
	}
}

// TestCarryPostureCutOwnRowsWinByStableKey proves a prior row whose stable key
// the claim emitted is not carried, even when the two rows name different
// resources: both would take one fact id in the new generation.
func TestCarryPostureCutOwnRowsWinByStableKey(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		priorPosture("i-a", testObservedAt), priorPosture("i-b", testObservedAt),
	}}}
	own := []facts.Envelope{
		ownPosture("posture-i-a", "i-renamed", nil),
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if got := resourceIDs(result.Facts); !reflect.DeepEqual(got, []string{"i-b"}) {
		t.Fatalf("carried resources = %v, want [i-b]; the claim holds the i-a row's stable key", got)
	}
}

// TestCarryPostureCutExpiresRowsOneByOne proves each carried posture row has
// its own age bound: a stale row drops without taking fresh rows with it.
func TestCarryPostureCutExpiresRowsOneByOne(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{
		priorPosture("i-fresh", expiryNow.Add(-time.Hour)),
		priorPosture("i-at-bound", expiryNow.Add(-testMaxAge)),
		priorPosture("i-stale", expiryNow.Add(-testMaxAge-time.Second)),
		priorPosture("i-unknown-age", time.Time{}),
	}}}
	own := []facts.Envelope{postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)}
	result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if got := resourceIDs(result.Facts); !reflect.DeepEqual(got, []string{"i-fresh", "i-at-bound"}) {
		t.Fatalf("carried resources = %v, want [i-fresh i-at-bound]", got)
	}
	if len(store.verifications) != 1 || len(store.verifications[0].Markers) != 1 {
		t.Fatalf("verifications = %+v, want one marker", store.verifications)
	}
	marker := store.verifications[0].Markers[0]
	if marker.CarriedFacts != 2 || !marker.OldestObservedAt.Equal(expiryNow.Add(-testMaxAge)) {
		t.Fatalf("marker = %+v, want 2 carried rows, oldest at the bound", marker)
	}
}

func TestCarryPostureCutWithoutCarryableRowsArmsNoWriter(t *testing.T) {
	t.Parallel()
	cases := map[string]Source{
		"no predecessor":       {},
		"predecessor, no rows": {GenerationID: "gen-old"},
		"every row expired": {GenerationID: "gen-old", Facts: []StoredFact{
			priorPosture("i-stale", expiryNow.Add(-testMaxAge-time.Hour)),
		}},
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeStore{source: source}
			result, err := expiryCarrier(t, store, testMaxAge, nil, nil).Carry(context.Background(), testItem(),
				[]facts.Envelope{postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)}, nil)
			if err != nil {
				t.Fatalf("Carry() error = %v", err)
			}
			if len(store.queries) != 1 {
				t.Fatalf("source reads = %d, want 1", len(store.queries))
			}
			assertNothingCarried(t, result, store)
		})
	}
}

// TestCarryWithoutPostureWarningLeavesPostureRowsAlone proves a complete read
// still prunes: without the warning nothing is read or carried.
func TestCarryWithoutPostureWarningLeavesPostureRowsAlone(t *testing.T) {
	t.Parallel()
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{priorPosture("i-b", testObservedAt)}}}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(),
		[]facts.Envelope{ownPosture("posture-i-a", "i-a", nil)}, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(store.queries) != 0 || len(result.Facts) != 0 || result.StateWriter != nil {
		t.Fatalf("Carry() = %d facts, %d reads; want nothing without the warning", len(result.Facts), len(store.queries))
	}
}

// TestCarryPostureCutHonorsLiveGrants proves a carried posture row still needs
// a live producer grant, and an unreadable grant set fails the claim.
func TestCarryPostureCutHonorsLiveGrants(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout)}
	store := &fakeStore{source: Source{GenerationID: "gen-old", Facts: []StoredFact{priorPosture("i-b", testObservedAt)}}}
	denied := func(string, string) (bool, error) { return false, nil }
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, denied)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	assertNothingCarried(t, result, store)

	unreadable := func(string, string) (bool, error) { return false, errors.New("grants unavailable") }
	_, err = newTestCarrier(t, store).Carry(context.Background(), testItem(), own, unreadable)
	var grantErr *GrantReadError
	if !errors.As(err, &grantErr) {
		t.Fatalf("Carry() error = %v, want *GrantReadError", err)
	}
}

// sequenceStore answers each source read with the next source.
type sequenceStore struct {
	fakeStore
	sources []Source
}

func (s *sequenceStore) ReadCarrySource(_ context.Context, query SourceQuery) (Source, error) {
	s.queries = append(s.queries, query)
	source := s.sources[0]
	s.sources = s.sources[1:]
	return source, nil
}

// TestCarryPostureCutAndFailedSliceShareOneSource proves a claim with both a
// throttled service and a cut posture read verifies one source for both, and
// refuses retryably when the predecessor moves between the two reads.
func TestCarryPostureCutAndFailedSliceShareOneSource(t *testing.T) {
	t.Parallel()
	own := []facts.Envelope{
		warningFact(t, "guardduty", postureRegion, awsv1.WarningKindLoaderFailed, awsv1.ErrorClassThrottled, "loader-failed"),
		postureWarning(t, "inspector2", postureRegion, awsv1.ErrorClassNetworkTimeout),
	}
	slice := Source{GenerationID: "gen-old", Facts: serviceRows("guardduty", 0, testObservedAt)}
	cut := Source{GenerationID: "gen-old", Facts: []StoredFact{priorPosture("i-b", testObservedAt)}}

	store := &sequenceStore{sources: []Source{slice, cut}}
	result, err := newTestCarrier(t, store).Carry(context.Background(), testItem(), own, nil)
	if err != nil {
		t.Fatalf("Carry() error = %v", err)
	}
	if len(result.Facts) != 3 || len(store.verifications) != 1 {
		t.Fatalf("carried %d facts with %d writers, want 3 facts and one writer", len(result.Facts), len(store.verifications))
	}
	markers := store.verifications[0].Markers
	if len(markers) != 2 || markers[0].ServiceKind != "guardduty" || markers[0].Effect != "" ||
		markers[1].ServiceKind != "inspector2" || markers[1].Effect != cloud.AWSWarningEffectPostureTruncated {
		t.Fatalf("markers = %+v, want the guardduty slice then the inspector2 cut", markers)
	}

	moved := &sequenceStore{sources: []Source{slice, {GenerationID: "gen-newer", Facts: cut.Facts}}}
	_, err = newTestCarrier(t, moved).Carry(context.Background(), testItem(), own, nil)
	var changed *SourceChangedError
	if !errors.As(err, &changed) || changed.TerminalFailure() {
		t.Fatalf("Carry() error = %v, want a retryable *SourceChangedError", err)
	}
}

// TestPostureIdentityMatchesReducerUID pins the host's own-rows-win identity to
// the identity the finding reducer keys posture nodes on: two payloads are one
// resource here exactly when the reducer gives them one UID.
func TestPostureIdentityMatchesReducerUID(t *testing.T) {
	t.Parallel()
	base := posturePayload("inspector2", postureRegion, "i-a", true)
	uid := func(payload map[string]any) string {
		field := func(name string) string { value, _ := payload[name].(string); return value }
		return finding.ComputePostureUID(testScopeID, field("provider"), field("source_service"), field("account_id"),
			field("region"), field("resource_type"), field("resource_id"))
	}
	for field, value := range map[string]string{
		"provider": " AWS ", "source_service": "Inspector2", "account_id": " " + postureAcct, "region": "US-East-1",
		"resource_type": "AWS_EC2_INSTANCE", "resource_id": "I-A",
	} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			other := maps.Clone(base)
			other[field] = value
			if got, want := postureIdentityOf(base) == postureIdentityOf(other), uid(base) == uid(other); got != want {
				t.Fatalf("host identity equal = %v, reducer UID equal = %v for %s %q", got, want, field, value)
			}
		})
	}
}
