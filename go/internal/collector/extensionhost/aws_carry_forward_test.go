// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// carryTestStore is an awscarry.Store that returns a fixed source and
// records which writers ran, in order.
type carryTestStore struct {
	source  awscarry.Source
	readErr error
	ran     *[]string
}

func (s *carryTestStore) ReadCarrySource(context.Context, awscarry.SourceQuery) (awscarry.Source, error) {
	return s.source, s.readErr
}

func (s *carryTestStore) VerifySourceWriter(awscarry.Verification) collector.GenerationStateWriter {
	return func(context.Context, collector.CommitExecutor) error {
		*s.ran = append(*s.ran, "carry-verify")
		return nil
	}
}

// carryTestPolicy is a commit policy that handles every claim and arms one
// writer, standing in for any other host-owned state writer.
type carryTestPolicy struct {
	writer collector.GenerationStateWriter
}

func (p carryTestPolicy) CommitPolicy(workflow.WorkItem, time.Time, []facts.Envelope) (ClaimCommitDecision, error) {
	return ClaimCommitDecision{Handled: true, StateWriter: p.writer}, nil
}

// awsCarryKinds are the core-owned kinds the AWS test manifest emits.
var awsCarryKinds = []string{"aws_warning", "aws_resource", "cloud_security_finding"}

func awsCarryManifest(grantedKinds ...string) (component.Manifest, []component.ProducerGrant) {
	manifest := testManifest()
	manifest.Spec.CollectorKinds = []string{"aws"}
	manifest.Spec.EmittedFacts = nil
	for _, kind := range awsCarryKinds {
		manifest.Spec.EmittedFacts = append(manifest.Spec.EmittedFacts, component.FactFamily{
			Kind: kind, SchemaVersions: []string{"1.0.0"}, SourceConfidence: []string{"reported"},
		})
	}
	var grants []component.ProducerGrant
	for _, kind := range grantedKinds {
		grants = append(grants, component.ProducerGrant{
			ProducerID: manifest.Metadata.ID, Version: manifest.Metadata.Version, Kind: kind,
			SchemaVersions: []string{"1.0.0"}, Scope: "aws", ExpiresAt: time.Now().Add(time.Hour).UTC(),
		})
	}
	return manifest, grants
}

func awsCarryItem() workflow.WorkItem {
	item := testWorkItem()
	item.CollectorKind = scope.CollectorAWS
	item.SourceSystem = "aws"
	item.ScopeID = "aws:123456789012:us-east-1"
	return item
}

// throttledGuardDutyResult is a partial result whose guardduty loader was
// throttled: one warning and an unrelated s3 bucket.
func throttledGuardDutyResult(t *testing.T, item workflow.WorkItem) sdkcollector.Result {
	t.Helper()
	service, class := "guardduty", awsv1.ErrorClassThrottled
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: "us-east-1", ServiceKind: &service,
		WarningKind: awsv1.WarningKindLoaderFailed, ErrorClass: &class,
		Attributes: map[string]any{"operation": "Load", "resource": "region:us-east-1", "effect": "loader-failed"},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	result := baseResult(item, sdkcollector.ResultPartial)
	result.Claim.CollectorKind = string(scope.CollectorAWS)
	ref := func(key string) sdkcollector.SourceRef {
		return sdkcollector.SourceRef{
			SourceSystem: "aws", ScopeID: item.ScopeID, GenerationID: item.GenerationID,
			FactKey: key, URI: "aws://account/123456789012", RecordID: key,
		}
	}
	result.Facts = []sdkcollector.Fact{
		{
			Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn:guardduty:us-east-1",
			SourceConfidence: "reported", ObservedAt: testObservedAt(), SourceRef: ref("warn:guardduty:us-east-1"), Payload: payload,
		},
		{
			Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: "bucket-1",
			SourceConfidence: "reported", ObservedAt: testObservedAt(), SourceRef: ref("bucket-1"),
			Payload: map[string]any{"service_kind": "s3", "region": "us-east-1"},
		},
	}
	result.Statuses = []sdkcollector.Status{{Class: sdkcollector.StatusWarning, Partial: true}}
	return result
}

func guardDutySource() awscarry.Source {
	older := testObservedAt().Add(-24 * time.Hour)
	return awscarry.Source{GenerationID: "generation-0", Facts: []awscarry.StoredFact{
		{
			FactKind: "cloud_security_finding", StableFactKey: "guardduty:gd-1", SchemaVersion: "1.0.0",
			SourceConfidence: "reported", SourceSystem: "aws", ObservedAt: older,
			Payload: map[string]any{"source_service": "guardduty", "region": "us-east-1"},
		},
		{
			FactKind: "aws_resource", StableFactKey: "detector-1", SchemaVersion: "1.0.0",
			SourceConfidence: "reported", SourceSystem: "aws", ObservedAt: older,
			Payload: map[string]any{"service_kind": "guardduty", "region": "us-east-1"},
		},
	}}
}

func newAWSCarrySource(
	t *testing.T, store awscarry.Store, grants []component.ProducerGrant, live []component.ProducerGrant,
	policy ClaimCommitPolicy,
) (*Source, *recordingRunner) {
	t.Helper()
	manifest, _ := awsCarryManifest()
	carrier, err := awscarry.NewCarrier(awscarry.CarrierConfig{
		Store: store, ComponentID: manifest.Metadata.ID, MaxAge: awscarry.DefaultMaxAge, Now: testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	item := awsCarryItem()
	runner := &recordingRunner{result: throttledGuardDutyResult(t, item)}
	source, err := NewSource(Config{
		Manifest: manifest, CollectorInstanceID: "scorecard-instance", ScopeKind: scope.KindRepository,
		ConfigHandle: "cfg-scorecard", Runner: runner, Clock: testObservedAt, Grants: grants,
		LiveGrants:        func() ([]component.ProducerGrant, error) { return live, nil },
		ClaimCommitPolicy: policy, AWSCarryForward: carrier,
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	return source, runner
}

// TestSourceAppendsAWSCarryForwardFactsAndChainsWriter proves the host
// appends carried rows to the claim's own facts in the same stream and runs
// the carry verification before any other armed writer.
func TestSourceAppendsAWSCarryForwardFactsAndChainsWriter(t *testing.T) {
	t.Parallel()
	var ran []string
	_, grants := awsCarryManifest(awsCarryKinds...)
	policy := carryTestPolicy{writer: func(context.Context, collector.CommitExecutor) error {
		ran = append(ran, "policy")
		return nil
	}}
	source, _ := newAWSCarrySource(t, &carryTestStore{source: guardDutySource(), ran: &ran}, grants, grants, policy)

	collected, ok, err := source.NextClaimed(context.Background(), awsCarryItem())
	if err != nil || !ok {
		t.Fatalf("NextClaimed() = ok %v err %v, want a collected generation", ok, err)
	}
	keys := map[string]string{}
	for _, envelope := range collectFacts(t, collected) {
		keys[envelope.FactKind+"/"+envelope.StableFactKey] = envelope.GenerationID
	}
	for _, key := range []string{
		"aws_warning/warn:guardduty:us-east-1", "aws_resource/bucket-1",
		"cloud_security_finding/guardduty:gd-1", "aws_resource/detector-1",
	} {
		if keys[key] != "generation-1" {
			t.Fatalf("collected facts %v missing %s in the new generation", keys, key)
		}
	}
	if collected.StateWriter == nil {
		t.Fatal("StateWriter = nil, want the chained carry verification")
	}
	if err := collected.StateWriter(context.Background(), nil); err != nil {
		t.Fatalf("StateWriter() error = %v", err)
	}
	if len(ran) != 2 || ran[0] != "carry-verify" || ran[1] != "policy" {
		t.Fatalf("writers ran %v, want [carry-verify policy]", ran)
	}
}

// TestSourceAWSCarryForwardHonorsLiveGrants proves a row whose kind lost
// its live producer grant is not carried, while the granted kind is.
func TestSourceAWSCarryForwardHonorsLiveGrants(t *testing.T) {
	t.Parallel()
	var ran []string
	_, grants := awsCarryManifest(awsCarryKinds...)
	_, live := awsCarryManifest("aws_warning", "aws_resource")
	source, _ := newAWSCarrySource(t, &carryTestStore{source: guardDutySource(), ran: &ran}, grants, live, nil)

	collected, ok, err := source.NextClaimed(context.Background(), awsCarryItem())
	if err != nil || !ok {
		t.Fatalf("NextClaimed() = ok %v err %v", ok, err)
	}
	carriedDetector := false
	for _, envelope := range collectFacts(t, collected) {
		if envelope.FactKind == "cloud_security_finding" {
			t.Fatalf("carried %s without a live grant", envelope.StableFactKey)
		}
		carriedDetector = carriedDetector || envelope.StableFactKey == "detector-1"
	}
	if !carriedDetector {
		t.Fatal("granted aws_resource detector-1 was not carried")
	}
}

// TestSourceAWSCarryForwardReadFailureIsRetryable proves a failed source
// read fails the claim retryable under the carry failure class, so nothing
// commits and the claim re-plans.
func TestSourceAWSCarryForwardReadFailureIsRetryable(t *testing.T) {
	t.Parallel()
	var ran []string
	_, grants := awsCarryManifest(awsCarryKinds...)
	store := &carryTestStore{readErr: errors.New("connection reset"), ran: &ran}
	source, _ := newAWSCarrySource(t, store, grants, grants, nil)

	_, ok, err := source.NextClaimed(context.Background(), awsCarryItem())
	if ok {
		t.Fatal("NextClaimed() ok = true, want a failed claim")
	}
	assertFailure(t, err, awscarry.FailureClassSourceRead, false)
}

// TestSourceAWSCarryForwardGrantReadFailureIsRetryable proves an unreadable
// live grant set during carry fails the claim retryable under the grant-read
// class instead of committing the generation without the carried rows. The
// emission check reads the grants first and succeeds; the carry's read fails.
func TestSourceAWSCarryForwardGrantReadFailureIsRetryable(t *testing.T) {
	t.Parallel()
	var ran []string
	manifest, grants := awsCarryManifest(awsCarryKinds...)
	carrier, err := awscarry.NewCarrier(awscarry.CarrierConfig{
		Store: &carryTestStore{source: guardDutySource(), ran: &ran}, ComponentID: manifest.Metadata.ID,
		MaxAge: awscarry.DefaultMaxAge, Now: testObservedAt,
	})
	if err != nil {
		t.Fatalf("NewCarrier() error = %v", err)
	}
	item := awsCarryItem()
	reads := 0
	source, err := NewSource(Config{
		Manifest: manifest, CollectorInstanceID: "scorecard-instance", ScopeKind: scope.KindRepository,
		ConfigHandle: "cfg-scorecard", Runner: &recordingRunner{result: throttledGuardDutyResult(t, item)},
		Clock: testObservedAt, Grants: grants, AWSCarryForward: carrier,
		LiveGrants: func() ([]component.ProducerGrant, error) {
			reads++
			if reads > 1 {
				return nil, errors.New("grant store unavailable")
			}
			return grants, nil
		},
	})
	if err != nil {
		t.Fatalf("NewSource() error = %v", err)
	}
	_, ok, err := source.NextClaimed(context.Background(), item)
	if ok {
		t.Fatal("NextClaimed() ok = true, want a failed claim")
	}
	if reads < 2 {
		t.Fatalf("live grants read %d times, want the carry to read them after emission", reads)
	}
	assertFailure(t, err, awscarry.FailureClassGrantRead, false)
}
