// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

const (
	testComponentID = "collector-aws-cloud"
	testScopeID     = "aws:123456789012:core"
	testGeneration  = "gen-new"
)

var testObservedAt = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// testMaxAge is the default carry bound the tests run under.
const testMaxAge = 72 * time.Hour

// envelopeFor maps one SDK fact exactly as extensionhost.Source does.
func envelopeFor(fact sdkcollector.Fact) facts.Envelope {
	return factenvelope.InternalFromSDKFact(fact, factenvelope.InternalEnvelopeOptions{
		ComponentID:   testComponentID,
		ScopeID:       testScopeID,
		GenerationID:  testGeneration,
		CollectorKind: "aws",
		FencingToken:  7,
	})
}

// warningFact builds a typed aws_warning fact for one service/region.
func warningFact(t *testing.T, service, region, warningKind, errorClass, effect string) facts.Envelope {
	t.Helper()
	class := errorClass
	svc := service
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID:   "123456789012",
		Region:      region,
		ServiceKind: &svc,
		WarningKind: warningKind,
		ErrorClass:  &class,
		Attributes: map[string]any{
			"operation": "Load", "resource": "region:" + region, "effect": effect,
		},
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return envelopeFor(sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn-" + service + "-" + region + "-" + errorClass,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn-" + service, URI: "aws://warn", RecordID: service + ":" + region},
		Payload:   payload,
	})
}

// resourceFact builds an aws_resource fact carrying service_kind and region.
func resourceFact(service, region, key string) facts.Envelope {
	return envelopeFor(sdkcollector.Fact{
		Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://resource", RecordID: key},
		Payload: map[string]any{
			"account_id": "123456789012", "region": region, "service_kind": service,
			"arn": "arn:aws:" + service + ":" + region + ":123456789012:" + key, "resource_id": key,
		},
	})
}

// findingFact builds a cloud_security_finding fact keyed by source_service.
func findingFact(service, region, key string) facts.Envelope {
	return envelopeFor(sdkcollector.Fact{
		Kind: "cloud_security_finding", SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: testObservedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://finding", RecordID: key},
		Payload: map[string]any{
			"account_id": "123456789012", "region": region, "source_service": service, "finding_uid": key,
		},
	})
}
