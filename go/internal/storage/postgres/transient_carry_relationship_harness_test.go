// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"

	cloudjoin "github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
)

// awsCarryGoldenDir holds the collector relationship goldens the awscarry
// package pins (byte-identical copies; origins in its README).
var awsCarryGoldenDir = filepath.Join("..", "..", "collector", "extensionhost", "awscarry", "testdata")

const (
	awsCarryLambdaARN = "arn:aws:lambda:us-east-1:123456789012:function:carry-fn"
	awsCarryRoleARN   = "arn:aws:iam::123456789012:role/carry-fn-role"
)

// awsCarryWarningIn is awsCarryWarning for an explicit region.
func awsCarryWarningIn(t *testing.T, generationID, service, region, errorClass string, observedAt time.Time) facts.Envelope {
	t.Helper()
	return awsCarryWarningWithClaimRegions(t, generationID, service, region, errorClass, nil, observedAt)
}

// awsCarryWarningWithClaimRegions builds a loader_failed aws_warning with an
// optional attributes.claim_regions list for #12482 sole-loader tests.
func awsCarryWarningWithClaimRegions(
	t *testing.T, generationID, service, region, errorClass string, claimRegions []string, observedAt time.Time,
) facts.Envelope {
	t.Helper()
	svc, class := service, errorClass
	attrs := map[string]any{"operation": "Load", "resource": "region:" + region, "effect": "loader-failed"}
	if claimRegions != nil {
		attrs["claim_regions"] = claimRegions
	}
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: region, ServiceKind: &svc,
		WarningKind: "loader_failed", ErrorClass: &class,
		Attributes: attrs,
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn:" + service + ":" + region,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn:" + service, RecordID: service + ":" + region},
		Payload:   payload,
	})
}

// awsCarryTypedResource builds an aws_resource through the typed encoder, so
// the reducer's join index accepts it.
func awsCarryTypedResource(
	t *testing.T, generationID, service, region, resourceType, arn string, observedAt time.Time,
) facts.Envelope {
	t.Helper()
	svc, resourceARN := service, arn
	payload, err := factschema.EncodeAWSResource(awsv1.Resource{
		AccountID: "123456789012", ResourceID: arn, Region: region, ResourceType: resourceType,
		ARN: &resourceARN, ServiceKind: &svc,
	})
	if err != nil {
		t.Fatalf("encode resource: %v", err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: arn,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: arn, URI: "aws://" + service, RecordID: arn},
		Payload:   payload,
	})
}

// awsCarryLambdaRoleRelationship builds the lambda execution-role edge the
// way the collector's NewRelationshipFact does: typed fields plus
// service_kind and collector_instance_id flattened to the top level.
func awsCarryLambdaRoleRelationship(t *testing.T, generationID string, observedAt time.Time) facts.Envelope {
	t.Helper()
	source, target, targetType := awsCarryLambdaARN, awsCarryRoleARN, awsv1.ResourceTypeIAMRole
	payload, err := factschema.EncodeAWSRelationship(awsv1.Relationship{
		AccountID: "123456789012", Region: awsCarryRegion, RelationshipType: "lambda_function_uses_execution_role",
		SourceResourceID: source, TargetResourceID: target, SourceARN: &source, TargetARN: &target, TargetType: &targetType,
		Attributes: map[string]any{"service_kind": "lambda", "collector_instance_id": "aws-carry-proof", "attributes": nil},
	})
	if err != nil {
		t.Fatalf("encode relationship: %v", err)
	}
	key := source + "#execution-role#" + target
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_relationship", SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://lambda", RecordID: key},
		Payload:   payload,
	})
}

// awsCarryGoldenRelationship wraps one collector relationship golden payload
// verbatim; its stable key is the golden file name.
func awsCarryGoldenRelationship(t *testing.T, generationID, file string, observedAt time.Time) facts.Envelope {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(awsCarryGoldenDir, file))
	if err != nil {
		t.Fatalf("read golden %s: %v", file, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		t.Fatalf("decode golden %s: %v", file, err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_relationship", SchemaVersion: "1.0.0", StableKey: file,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: file, URI: "aws://golden", RecordID: file},
		Payload:   payload,
	})
}

// relationshipInputs loads a generation the way the AWS relationship
// reducer does (bounded kind load through the real factstore.FactStore, then the
// resource/relationship split) and returns the canonical edge rows plus the
// (kind/stable key -> payload) inputs of one service.
func (p *awsCarryProof) relationshipInputs(generationID, service string) ([]map[string]any, map[string]string) {
	p.t.Helper()
	envelopes, err := factload.LoadFactsForKinds(context.Background(), factstore.NewFactStore(SQLDB{DB: p.database}),
		awsCarryScopeID, generationID, []string{"aws_resource", "aws_relationship", "ec2_instance_posture"})
	if err != nil {
		p.t.Fatalf("load %s: %v", generationID, err)
	}
	resources, relationships := cloudjoin.SplitAWSFactEnvelopes(envelopes)
	rows, _, quarantined, err := cloud.ExtractAWSRelationshipEdgeRows(resources, relationships, awsCarryScopeID)
	if err != nil || len(quarantined) != 0 {
		p.t.Fatalf("extract edges for %s: err %v quarantined %d", generationID, err, len(quarantined))
	}
	inputs := map[string]string{}
	for _, envelope := range envelopes {
		if envelope.Payload["service_kind"] != service {
			continue
		}
		encoded, err := json.Marshal(envelope.Payload)
		if err != nil {
			p.t.Fatalf("encode payload: %v", err)
		}
		inputs[envelope.FactKind+"/"+envelope.StableFactKey] = string(encoded)
	}
	return rows, inputs
}

// hasEdge reports whether rows hold relationshipType.
func hasEdge(rows []map[string]any, relationshipType string) bool {
	for _, row := range rows {
		if row["relationship_type"] == relationshipType {
			return true
		}
	}
	return false
}
