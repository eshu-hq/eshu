// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// awsCarrySSMHostFact builds one SSM host fact with the payload keys the
// satellite writes (eshu-collector-aws-cloud a9f985e NewSSMHostApplicationFact
// and NewSSMHostPlatformFact). extra adds keys the satellite does not write.
func awsCarrySSMHostFact(generationID, kind, instanceID string, extra map[string]any, observedAt time.Time) facts.Envelope {
	payload := map[string]any{
		"partition": "aws", "account_id": "123456789012", "region": awsCarryRegion, "instance_id": instanceID,
		"resource_type": "AWS::EC2::Instance", "collector_instance_id": "aws-carry-proof",
	}
	switch kind {
	case "aws_ssm_host_application":
		payload["source_type"] = "AWS:Application"
		payload["schema_version"] = "1.0.0"
		payload["capture_time"] = "2026-11-30T08:00:00Z"
		payload["name"] = "example-agent"
	default:
		payload["source_type"] = "describe_instance_information"
		payload["observation_time"] = "2026-11-30T08:01:00Z"
		payload["platform_type"] = "Linux"
	}
	for key, value := range extra {
		payload[key] = value
	}
	key := kind + ":" + instanceID
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: kind, SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://ssm", RecordID: key},
		Payload:   payload,
	})
}

// TestAWSCarryForwardDropsSSMHostRowsOnDiscoveryThrottleLive pins the
// eshu-hq/eshu#12586 ruling through the real SQL reader and commit path. In
// gen-2 the ssm_host_inventory discovery call and guardduty are throttled and
// ec2 answers. guardduty's detector carries, the control that the reader
// works. None of gen-1's SSM host rows carry, including one with a stray
// top-level service_kind of ssm_host_inventory, which proves the exclusion is
// by kind and not by a missing payload key.
func TestAWSCarryForwardDropsSSMHostRowsOnDiscoveryThrottleLive(t *testing.T) {
	p := openAWSCarryProof(t)
	observed := time.Date(2026, time.November, 30, 8, 0, 0, 0, time.UTC)
	p.planAndCommit("gen-1", []facts.Envelope{
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_application", "i-00000000000000001", nil, observed),
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_platform", "i-00000000000000001", nil, observed),
		awsCarrySSMHostFact("gen-1", "aws_ssm_host_application", "i-00000000000000009",
			map[string]any{"service_kind": "ssm_host_inventory"}, observed),
		awsCarryTypedResource(t, "gen-1", "guardduty", awsCarryRegion, "aws_guardduty_detector", "detector-east", observed),
		awsCarryTypedResource(t, "gen-1", "ec2", awsCarryRegion, "aws_ec2_instance", "instance-east", observed),
	})
	ssmBaseline := 0
	for key := range p.rows("gen-1") {
		if strings.HasPrefix(key, "aws_ssm_host_") {
			ssmBaseline++
		}
	}
	if ssmBaseline != 3 {
		t.Fatalf("gen-1 holds %d SSM host rows, want 3 (proof would be vacuous)", ssmBaseline)
	}

	now := p.clock.Add(time.Minute)
	result := p.planAndCommit("gen-2", []facts.Envelope{
		awsCarryWarningIn(t, "gen-2", "ssm_host_inventory", awsCarryRegion, "throttled", now),
		awsCarryWarningIn(t, "gen-2", "guardduty", awsCarryRegion, "throttled", now),
		awsCarryTypedResource(t, "gen-2", "ec2", awsCarryRegion, "aws_ec2_instance", "instance-east", now),
	})
	var carried []string
	for _, envelope := range result.Facts {
		carried = append(carried, envelope.FactKind+"/"+envelope.StableFactKey)
	}
	if want := []string{"aws_resource/detector-east"}; !slices.Equal(carried, want) {
		t.Fatalf("gen-2 carried %v, want %v", carried, want)
	}
	gen2 := p.rows("gen-2")
	if _, ok := gen2["aws_resource/detector-east"]; !ok {
		t.Fatal("gen-2 did not commit the carried guardduty detector")
	}
	for key := range gen2 {
		if strings.HasPrefix(key, "aws_ssm_host_") {
			t.Fatalf("gen-2 holds SSM host row %s after a throttled discovery call", key)
		}
	}
}
