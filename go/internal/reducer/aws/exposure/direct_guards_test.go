// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestHasLiveEC2InstancePostureRejectsUndecodableAndAcceptsValid(t *testing.T) {
	t.Parallel()

	bad := facts.Envelope{
		FactID:   "f-bad",
		FactKind: cloud.EC2InstancePostureFactKind,
		Payload:  map[string]any{"instance_id": 123}, // malformed payload fails schema decode
	}
	if HasLiveEC2InstancePosture([]facts.Envelope{bad}) {
		t.Fatal("HasLiveEC2InstancePosture(undecodable) = true, want false")
	}

	good := facts.Envelope{
		FactID:   "f-good",
		FactKind: cloud.EC2InstancePostureFactKind,
		Payload: map[string]any{
			"account_id":  "123456789012",
			"region":      "us-east-1",
			"instance_id": "i-0123456789abcdef0",
		},
	}
	if !HasLiveEC2InstancePosture([]facts.Envelope{bad, good}) {
		t.Fatal("HasLiveEC2InstancePosture(valid) = false, want true")
	}
}

func TestLambdaInVPCCoversVPCConfigAndTopLevelFallbacks(t *testing.T) {
	t.Parallel()

	if lambdaInVPC(indirectResource{attrs: map[string]any{}}) {
		t.Fatal("empty attrs must not be in VPC")
	}
	if lambdaInVPC(indirectResource{attrs: map[string]any{"vpc_config": map[string]any{}}}) {
		t.Fatal("empty vpc_config must not be in VPC")
	}
	if lambdaInVPC(indirectResource{attrs: map[string]any{"vpc_config": map[string]any{"vpc_id": "   "}}}) {
		t.Fatal("blank vpc_config.vpc_id must not be in VPC")
	}
	if !lambdaInVPC(indirectResource{attrs: map[string]any{"vpc_config": map[string]any{"vpc_id": "vpc-1"}}}) {
		t.Fatal("non-empty vpc_config.vpc_id must be in VPC")
	}
	if !lambdaInVPC(indirectResource{attrs: map[string]any{"vpc_id": "vpc-2"}}) {
		t.Fatal("top-level vpc_id must be in VPC")
	}
}

func TestIndirectTopologyAddLoadBalancerFallbackPreservesNonEmptyFields(t *testing.T) {
	t.Parallel()

	topo := &indirectTopology{
		lbs:         map[string]indirectLB{},
		lbUIDsByDNS: map[string][]string{},
	}
	// Fallback reads untyped attrs.scheme and attrs.type when typed scheme is empty.
	topo.addLoadBalancer(indirectResource{
		uid: "lb-1",
		attrs: map[string]any{
			"scheme": "internet-facing",
			"type":   "application",
		},
	})
	got := topo.lbs["lb-1"]
	if got.scheme != "internet-facing" || got.lbType != "application" {
		t.Fatalf("lb-1 = (scheme=%q, lbType=%q), want (internet-facing, application)", got.scheme, got.lbType)
	}

	// Blank fallback attrs must not overwrite already-decoded values.
	topo.addLoadBalancer(indirectResource{
		uid:   "lb-2",
		attrs: map[string]any{"scheme": "", "type": ""},
	})
	if topo.lbs["lb-2"].scheme != "" || topo.lbs["lb-2"].lbType != "" {
		t.Fatalf("lb-2 unexpected non-empty values: %+v", topo.lbs["lb-2"])
	}
}

func TestIndexListenerRouteToTGMatchesRuleARN(t *testing.T) {
	t.Parallel()

	ruleARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener-rule/app/lb/1/2/3"
	ruleUID := "uid-rule-1"
	topo := &indirectTopology{
		resourcesByUID:   map[string]indirectResource{},
		listenerByRule:   map[string]string{},
		routesByRule:     map[string][]indirectRouteHop{},
		routesByListener: map[string][]indirectRouteHop{},
		uidsByARN:        map[string][]string{ruleARN: {ruleUID}},
	}
	topo.indexListenerRouteToTG("f-1", "uid-listener-1", "uid-tg-1", map[string]any{
		"routes": []any{
			map[string]any{"rule_arn": ""},
			map[string]any{"rule_arn": ruleARN},
		},
	})
	hops := topo.routesByListener["uid-listener-1"]
	if len(hops) != 1 || hops[0].ruleUID != ruleUID {
		t.Fatalf("routesByListener = %+v, want 1 hop with ruleUID=%q", hops, ruleUID)
	}
}

func TestExtractS3InternetExposureRowsSortsByUIDAscending(t *testing.T) {
	t.Parallel()

	acct, region := "123456789012", "us-east-1"
	resources := []facts.Envelope{
		s3BucketResourceEnvelope(acct, region, "a-bucket"),
		s3BucketResourceEnvelope(acct, region, "z-bucket"),
	}
	postures := []facts.Envelope{
		s3InternetExposurePostureEnvelope("f-a", acct, region, "a-bucket", map[string]any{
			"public_access_block_enabled": false,
			"policy_allows_public_access": true,
		}),
		s3InternetExposurePostureEnvelope("f-z", acct, region, "z-bucket", map[string]any{
			"public_access_block_enabled": false,
			"policy_allows_public_access": true,
		}),
	}
	rows, _, _, err := ExtractS3InternetExposureRows(resources, postures)
	if err != nil {
		t.Fatalf("ExtractS3InternetExposureRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	uidA := s3BucketUID(acct, region, "a-bucket")
	uidZ := s3BucketUID(acct, region, "z-bucket")
	wantFirst, wantSecond := uidA, uidZ
	if uidZ < uidA {
		wantFirst, wantSecond = uidZ, uidA
	}
	if rows[0]["uid"] != wantFirst || rows[1]["uid"] != wantSecond {
		t.Fatalf("row uid order = [%v, %v], want [%s, %s]", rows[0]["uid"], rows[1]["uid"], wantFirst, wantSecond)
	}
}
