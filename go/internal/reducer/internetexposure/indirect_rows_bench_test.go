// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func indirectExposureBenchCorpus(backendCount int) IndirectExposureInput {
	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/BENCHCF1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/bench-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/bench-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/bench-tg/1"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/bench-waf/w1"
	)

	mkRes := func(id, rgn, rType, rID, arn string, attrs map[string]any) facts.Envelope {
		p := map[string]any{
			"account_id": acct, "region": rgn, "resource_type": rType,
			"resource_id": rID, "arn": arn,
		}
		if attrs != nil {
			p["attributes"] = attrs
		}
		return facts.Envelope{FactID: id, ScopeID: "scope-bench", GenerationID: "gen-bench", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0", Payload: p}
	}
	mkRel := func(id, relType, srcID, srcARN, dstID, dstARN, dstType string, attrs map[string]any) facts.Envelope {
		p := map[string]any{
			"account_id": acct, "region": region, "relationship_type": relType,
			"source_resource_id": srcID, "source_arn": srcARN,
			"target_resource_id": dstID, "target_arn": dstARN, "target_type": dstType,
		}
		if attrs != nil {
			p["attributes"] = attrs
		}
		return facts.Envelope{FactID: id, ScopeID: "scope-bench", GenerationID: "gen-bench", FactKind: cloud.AWSRelationshipFactKind, SchemaVersion: "1.0.0", Payload: p}
	}

	resources := make([]facts.Envelope, 0, backendCount+6)
	rels := make([]facts.Envelope, 0, backendCount+4)
	postures := make([]facts.Envelope, 0, backendCount)

	resources = append(resources,
		mkRes("f-cf", "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
			"enabled": true,
			"aliases": []any{"bench.example.com"},
			"origins": []any{map[string]any{
				"id":                  "alb-origin",
				"domain_name":         "bench-alb-1.us-east-1.elb.amazonaws.com",
				"custom_header_names": []any{"X-Origin-Verify"},
			}},
		}),
		mkRes("f-alb", region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
			"scheme": "internet-facing", "type": "application", "dns_name": "bench-alb-1.us-east-1.elb.amazonaws.com",
		}),
		mkRes("f-waf", region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
			"scope": "REGIONAL", "has_l7_managed_rules": true,
		}),
		mkRes("f-lis", region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"}),
		mkRes("f-tg", region, "aws_elbv2_target_group", tgARN, tgARN, nil),
	)
	rels = append(rels,
		mkRel("r-waf", "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil),
		mkRel("r-lis", "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		mkRel("r-tg", "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
	)

	for i := 0; i < backendCount; i++ {
		instID := fmt.Sprintf("i-%08d", i)
		instARN := fmt.Sprintf("arn:aws:ec2:%s:%s:instance/%s", region, acct, instID)
		resources = append(resources, mkRes(fmt.Sprintf("f-ec2-%d", i), region, "aws_ec2_instance", instID, instARN, nil))
		rels = append(rels, mkRel(fmt.Sprintf("r-tgt-%d", i), "elbv2_target_group_targets_instance", tgARN, tgARN, instID, instARN, "aws_ec2_instance", map[string]any{"health_state": "healthy"}))
		postures = append(postures, facts.Envelope{
			FactID: fmt.Sprintf("f-p-%d", i), ScopeID: "scope-bench", GenerationID: "gen-bench", FactKind: cloud.EC2InstancePostureFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"account_id": acct, "region": region, "instance_id": instID,
				"arn": instARN, "resource_type": "aws_ec2_instance", "public_ip_associated": false,
			},
		})
	}

	cfWAF := []facts.Envelope{{
		FactID: "f-cf-waf", ScopeID: "cloudflare:acc-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id": "acc-1", "ruleset_id": "rs-1", "name": "Bench WAF",
			"kind": "zone", "phase": "http_request_firewall_managed",
			"zone_name": "bench.example.com", "enabled": true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}}

	return IndirectExposureInput{
		ScopeID:               "scope-bench",
		GenerationID:          "gen-bench",
		ResourceEnvelopes:     resources,
		RelationshipEnvelopes: rels,
		EC2PostureEnvelopes:   postures,
		CloudflareEnvelopes:   cfWAF,
	}
}

// BenchmarkExtractIndirectExposure measures Phase 2 indirect exposure topology
// resolution and row construction across an ALB+CloudFront+WAF+EC2 corpus.
func BenchmarkExtractIndirectExposure(b *testing.B) {
	input := indirectExposureBenchCorpus(200)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		res, err := ExtractIndirectExposureRows(input)
		if err != nil {
			b.Fatalf("ExtractIndirectExposureRows() error = %v", err)
		}
		if len(res.EdgeRows) != 400 || len(res.NodeRows) != 200 {
			b.Fatalf("unexpected row counts: edges=%d nodes=%d", len(res.EdgeRows), len(res.NodeRows))
		}
	}
}
