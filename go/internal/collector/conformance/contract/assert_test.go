// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/code"
	"github.com/eshu-hq/eshu/go/internal/facts/incident"
)

func TestAssertFactKinds(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind},
			{Kind: cloud.AWSRelationshipFactKind},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSRelationshipFactKind},
	}
	AssertFactShape(t, contract, envelopes) // should not fail
}

func TestAssertRequiredPayloadKeys(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind, RequiredPayloadKeys: []string{"arn", "resource_type"}},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind, Payload: map[string]any{"arn": "a", "resource_type": "t"}},
	}
	AssertFactShape(t, contract, envelopes)
}

func TestValidateCollectorKind(t *testing.T) {
	contract := CollectorContract{
		CollectorKind: "aws",
		FactKinds: []FactKindShape{
			{Kind: cloud.AWSResourceFactKind},
		},
	}
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind, CollectorKind: "aws"},
	}
	ValidateCollectorKind(t, contract, envelopes) // should not fail
}

func TestEnvelopeCounts(t *testing.T) {
	envelopes := []facts.Envelope{
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSResourceFactKind},
		{FactKind: cloud.AWSRelationshipFactKind},
	}
	counts := EnvelopeCounts(envelopes)
	if counts[cloud.AWSResourceFactKind] != 2 {
		t.Errorf("aws_resource count = %d, want 2", counts[cloud.AWSResourceFactKind])
	}
	if counts[cloud.AWSRelationshipFactKind] != 1 {
		t.Errorf("aws_relationship count = %d, want 1", counts[cloud.AWSRelationshipFactKind])
	}
}

func TestGeneratedContractsIncludeAWS(t *testing.T) {
	contracts := Contracts()
	if len(contracts) == 0 {
		t.Fatal("Contracts() returned empty slice")
	}
	foundAWS := false
	for _, c := range contracts {
		if c.CollectorKind == "aws" && len(c.FactKinds) > 0 {
			foundAWS = true
			break
		}
	}
	if !foundAWS {
		t.Fatal("Contracts() missing generated aws collector contract")
	}
}

func TestGeneratedContractsIncludeCanonicalCloudIncidentAndDataflow(t *testing.T) {
	t.Parallel()

	byCollector := make(map[string]map[string][]string)
	for _, c := range Contracts() {
		kinds := make(map[string][]string, len(c.FactKinds))
		for _, fk := range c.FactKinds {
			if strings.HasPrefix(fk.Kind, "dev.eshu.collector.aws-cloud.") {
				t.Errorf("collector %q unexpectedly contains non-canonical kind %q", c.CollectorKind, fk.Kind)
			}
			kinds[fk.Kind] = fk.RequiredPayloadKeys
		}
		byCollector[c.CollectorKind] = kinds
	}

	fullCloudKinds := cloud.FactKinds()
	for _, collector := range []string{"aws", "azure", "gcp"} {
		kinds, ok := byCollector[collector]
		if !ok {
			t.Fatalf("Contracts() missing %q collector contract", collector)
		}
		for _, kind := range fullCloudKinds {
			reqKeys, exists := kinds[kind]
			if !exists {
				t.Errorf("collector %q missing canonical kind %q", collector, kind)
				continue
			}
			if !slices.Contains(reqKeys, "provider") {
				t.Errorf("collector %q kind %q required keys = %v, want to include \"provider\"", collector, kind, reqKeys)
			}
		}
	}

	cfKinds, ok := byCollector["cloudflare"]
	if !ok {
		t.Fatal("Contracts() missing \"cloudflare\" collector contract")
	}
	for _, kind := range []string{cloud.DNSRecordFactKind, cloud.ResourceFactKind, cloud.WarningFactKind} {
		reqKeys, exists := cfKinds[kind]
		if !exists {
			t.Errorf("collector \"cloudflare\" missing canonical kind %q", kind)
			continue
		}
		if !slices.Contains(reqKeys, "provider") {
			t.Errorf("collector \"cloudflare\" kind %q required keys = %v, want to include \"provider\"", kind, reqKeys)
		}
	}

	pdKinds, ok := byCollector["pagerduty"]
	if !ok {
		t.Fatal("Contracts() missing \"pagerduty\" collector contract")
	}
	wantIncidentObserved := []string{
		incident.IncidentRoutingObservedServiceFactKind,
		incident.IncidentRoutingObservedIntegrationFactKind,
		incident.IncidentRoutingObservedEscalationPolicyFactKind,
		incident.IncidentRoutingObservedScheduleFactKind,
		incident.IncidentRoutingObservedServiceDependencyFactKind,
	}
	for _, kind := range wantIncidentObserved {
		reqKeys, exists := pdKinds[kind]
		if !exists {
			t.Errorf("collector \"pagerduty\" missing canonical kind %q", kind)
			continue
		}
		if !slices.Contains(reqKeys, "provider") {
			t.Errorf("collector \"pagerduty\" kind %q required keys = %v, want to include \"provider\"", kind, reqKeys)
		}
	}

	gitKinds, ok := byCollector["git"]
	if !ok {
		t.Fatal("Contracts() missing \"git\" collector contract")
	}
	for _, kind := range code.DataflowFactKinds() {
		if _, exists := gitKinds[kind]; !exists {
			t.Errorf("collector \"git\" missing code_dataflow kind %q", kind)
		}
	}
	for _, kind := range []string{"content", "content_entity", "shared_followup"} {
		if _, exists := gitKinds[kind]; !exists {
			t.Errorf("collector \"git\" missing git kind %q", kind)
		}
	}
}
