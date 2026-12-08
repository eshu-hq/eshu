// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssm

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	ssmhostreducer "github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func testBounds() ssmhostreducer.Bounds {
	return ssmhostreducer.Bounds{
		MaxCaptureAge:             24 * time.Hour,
		MaxCrossTypeSkew:          2 * time.Hour,
		MaxPlatformObservationAge: 24 * time.Hour,
	}
}

func appEnv(factID, instanceID, captureTime, name, version string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "aws-ssm:111111111111:us-east-1",
		GenerationID: "gen-1",
		FactKind:     cloud.SSMHostApplicationFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "111111111111",
			"region":         "us-east-1",
			"instance_id":    instanceID,
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "AWS:Application",
			"schema_version": "1.0",
			"capture_time":   captureTime,
			"name":           name,
			"version":        version,
		},
	}
}

func platformEnv(factID, instanceID, captureTime, obsTime string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "aws-ssm:111111111111:us-east-1",
		GenerationID: "gen-1",
		FactKind:     cloud.SSMHostPlatformFactKind,
		ObservedAt:   time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		Payload: map[string]any{
			"partition":        "aws",
			"account_id":       "111111111111",
			"region":           "us-east-1",
			"instance_id":      instanceID,
			"resource_type":    "AWS::EC2::Instance",
			"platform_type":    "Linux",
			"platform_name":    "AmazonLinux",
			"platform_version": "2",
			"source_type":      "ssm_inventory",
			"capture_time":     captureTime,
			"observation_time": obsTime,
		},
	}
}

func TestMatchHostInventoryPositiveStaleAndUnrelatedNegative(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	freshCapture := now.Add(-30 * time.Minute).Format(time.RFC3339)
	staleCapture := now.Add(-48 * time.Hour).Format(time.RFC3339)
	obsTime := now.Add(-15 * time.Minute).Format(time.RFC3339)

	envelopes := []facts.Envelope{
		appEnv("app-fresh-tomcat", "i-0fresh", freshCapture, "apache-tomcat", "8.5.50"),
		appEnv("app-fresh-custom", "i-0fresh", freshCapture, "custom-internal-worker", "1.0.0"),
		platformEnv("plat-fresh", "i-0fresh", freshCapture, obsTime),
		appEnv("app-stale-tomcat", "i-0stale", staleCapture, "apache-tomcat", "8.5.50"),
		platformEnv("plat-stale", "i-0stale", staleCapture, obsTime),
	}

	idx, err := BuildIndex(envelopes, testBounds(), now)
	if err != nil {
		t.Fatalf("BuildIndex: %v", err)
	}

	products := []supplychainmodel.AffectedProduct{
		{
			FactID:              "prod-tomcat",
			CVEID:               "CVE-2020-1938",
			Criteria:            "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
			VersionEndExcluding: "8.5.51",
			Vulnerable:          true,
		},
	}

	matches := MatchProducts(idx, products)
	if len(matches) != 1 {
		t.Fatalf("len(matches) = %d, want 1 fresh match only (got=%+v)", len(matches), matches)
	}
	m := matches[0]
	if m.HostInstanceID != "i-0fresh" {
		t.Errorf("HostInstanceID = %q, want i-0fresh", m.HostInstanceID)
	}
	if m.SubjectKind != "ec2_instance" || m.SubjectID != "i-0fresh" {
		t.Errorf("Subject = (%q, %q), want (ec2_instance, i-0fresh)", m.SubjectKind, m.SubjectID)
	}
	if m.Match.Confidence != "cpe_mapped" {
		t.Errorf("Confidence = %q, want cpe_mapped", m.Match.Confidence)
	}
	if len(m.EvidencePath) < 2 {
		t.Errorf("EvidencePath = %v, want application+platform evidence path", m.EvidencePath)
	}
}
