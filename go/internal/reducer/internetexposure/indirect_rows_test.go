// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func indirectResourceEnvelope(factID, acct, region, resType, resID, arn string, attrs map[string]any, anchors ...string) facts.Envelope {
	payload := map[string]any{
		"account_id":    acct,
		"region":        region,
		"resource_type": resType,
		"resource_id":   resID,
		"arn":           arn,
	}
	if attrs != nil {
		payload["attributes"] = attrs
	}
	if len(anchors) > 0 {
		payload["correlation_anchors"] = anchors
	}
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	}
}

func indirectRelEnvelope(factID, acct, region, relType, srcID, srcARN, dstID, dstARN, dstType string, attrs map[string]any) facts.Envelope {
	payload := map[string]any{
		"account_id":         acct,
		"region":             region,
		"relationship_type":  relType,
		"source_resource_id": srcID,
		"source_arn":         srcARN,
		"target_resource_id": dstID,
		"target_arn":         dstARN,
		"target_type":        dstType,
	}
	if attrs != nil {
		payload["attributes"] = attrs
	}
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.AWSRelationshipFactKind,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	}
}

func indirectPostureEnvelope(factID, acct, region, instanceID string, publicIP bool) facts.Envelope {
	return facts.Envelope{
		FactID:        factID,
		ScopeID:       "scope-1",
		GenerationID:  "gen-1",
		FactKind:      cloud.EC2InstancePostureFactKind,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           acct,
			"region":               region,
			"instance_id":          instanceID,
			"arn":                  "arn:aws:ec2:" + region + ":" + acct + ":instance/" + instanceID,
			"resource_type":        "aws_ec2_instance",
			"public_ip_associated": publicIP,
		},
	}
}

func TestExtractIndirectExposurePositivePrivateEC2BehindInternetALBAndWAFVariants(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/pub-alb/1234"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/pub-alb/1234/abcd"
		ruleAR = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener-rule/app/pub-alb/1234/abcd/r1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/app-tg/9999"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/edge-waf/w1"
	)

	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme":   "internet-facing",
		"type":     "application",
		"dns_name": "pub-alb-1234.us-east-1.elb.amazonaws.com",
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{
		"port":     443,
		"protocol": "HTTPS",
	})
	rule := indirectResourceEnvelope("f-rule", acct, region, "aws_elbv2_rule", ruleAR, ruleAR, map[string]any{
		"priority": "10",
	})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, map[string]any{
		"port":        8080,
		"protocol":    "HTTP",
		"target_type": "instance",
	})
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-priv1",
		"arn:aws:ec2:us-east-1:111122223333:instance/i-priv1", nil)
	posture := indirectPostureEnvelope("f-posture", acct, region, "i-priv1", false)

	baseRels := []facts.Envelope{
		indirectRelEnvelope("r-lb-lis", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r-lis-rule", acct, region, "elbv2_listener_has_rule", lisARN, lisARN, ruleAR, ruleAR, "aws_elbv2_rule", nil),
		indirectRelEnvelope("r-rule-tg", acct, region, "elbv2_listener_routes_to_target_group", ruleAR, ruleAR, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r-tg-ec2", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-priv1", ec2ARN(acct, region, "i-priv1"), "aws_ec2_instance", map[string]any{
			"target_id": "i-priv1",
			"port":      8080,
		}),
	}

	albUID := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_load_balancer", albARN)
	lisUID := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_listener", lisARN)
	ruleUID := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_rule", ruleAR)
	tgUID := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_target_group", tgARN)
	ec2UID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", "i-priv1")

	t.Run("protected L7 WAF", func(t *testing.T) {
		waf := indirectResourceEnvelope("f-waf", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
			"scope":                "REGIONAL",
			"default_action":       "ALLOW",
			"has_l7_managed_rules": true,
			"managed_rule_groups":  []any{"AWSManagedRulesCommonRuleSet"},
		})
		wafRel := indirectRelEnvelope("r-waf", acct, region, "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil)
		got, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ResourceEnvelopes:     []facts.Envelope{alb, lis, rule, tg, ec2, waf},
			RelationshipEnvelopes: append(slices.Clone(baseRels), wafRel),
			EC2PostureEnvelopes:   []facts.Envelope{posture},
		})
		if err != nil {
			t.Fatalf("ExtractIndirectExposureRows error = %v", err)
		}
		if len(got.EdgeRows) != 1 || len(got.NodeRows) != 1 {
			t.Fatalf("edges=%d nodes=%d, want (1, 1)", len(got.EdgeRows), len(got.NodeRows))
		}
		edge := got.EdgeRows[0]
		if edge["backend_uid"] != ec2UID || edge["entry_point_uid"] != albUID {
			t.Fatalf("edge endpoints = (%v -> %v), want (%s -> %s)", edge["backend_uid"], edge["entry_point_uid"], ec2UID, albUID)
		}
		if edge["exposure_mode"] != ExposureModeALBTarget || edge["waf_posture"] != WAFPostureProtectedL7 || edge["origin_bypass_risk"] != false {
			t.Fatalf("unexpected edge posture: %+v", edge)
		}
		wantVia := []string{lisUID, ruleUID, tgUID}
		if !slices.Equal(edge["via_uids"].([]string), wantVia) || edge["hop_count"] != 4 {
			t.Fatalf("via_uids/hop_count = (%v, %v), want (%v, 4)", edge["via_uids"], edge["hop_count"], wantVia)
		}
		node := got.NodeRows[0]
		if node["uid"] != ec2UID || node["indirectly_exposed"] != true || node["state"] != IndirectExposureStateExposed {
			t.Fatalf("unexpected node exposure row: %+v", node)
		}
	})

	t.Run("WAF attached without L7 rules", func(t *testing.T) {
		waf := indirectResourceEnvelope("f-waf-no-l7", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
			"scope":                "REGIONAL",
			"default_action":       "ALLOW",
			"has_l7_managed_rules": false,
			"ip_set_rule_count":    1,
		})
		wafRel := indirectRelEnvelope("r-waf", acct, region, "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil)
		got, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ResourceEnvelopes:     []facts.Envelope{alb, lis, rule, tg, ec2, waf},
			RelationshipEnvelopes: append(slices.Clone(baseRels), wafRel),
			EC2PostureEnvelopes:   []facts.Envelope{posture},
		})
		if err != nil {
			t.Fatalf("ExtractIndirectExposureRows error = %v", err)
		}
		if len(got.EdgeRows) != 1 || got.EdgeRows[0]["waf_posture"] != WAFPostureWAFNoL7Rules {
			t.Fatalf("waf_posture = %v, want %s", got.EdgeRows, WAFPostureWAFNoL7Rules)
		}
	})

	t.Run("no WAF on internet-facing ALB sets bypass risk", func(t *testing.T) {
		got, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ResourceEnvelopes:     []facts.Envelope{alb, lis, rule, tg, ec2},
			RelationshipEnvelopes: baseRels,
			EC2PostureEnvelopes:   []facts.Envelope{posture},
		})
		if err != nil {
			t.Fatalf("ExtractIndirectExposureRows error = %v", err)
		}
		if len(got.EdgeRows) != 1 || got.EdgeRows[0]["waf_posture"] != WAFPostureNoWAF || got.EdgeRows[0]["origin_bypass_risk"] != true {
			t.Fatalf("expected no_waf and origin_bypass_risk=true, got %+v", got.EdgeRows)
		}
	})
}

func TestExtractIndirectExposureViaASGAndCloudFrontOriginBypass(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/EDFDVBD632BHDS5"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/pub-alb/1234"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/pub-alb/1234/abcd"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/asg-tg/9999"
		asgARN = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:uuid:autoScalingGroupName/web-asg"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:global/webacl/cf-waf/c1"
	)

	cf := indirectResourceEnvelope("f-cf", acct, "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"origins": []any{
			map[string]any{
				"id":          "alb-origin",
				"domain_name": "pub-alb-1234.us-east-1.elb.amazonaws.com",
			},
		},
	})
	wafCF := indirectResourceEnvelope("f-cf-waf", acct, "aws-global", "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
		"scope":                "CLOUDFRONT",
		"has_l7_managed_rules": true,
	})
	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme":   "internet-facing",
		"type":     "application",
		"dns_name": "pub-alb-1234.us-east-1.elb.amazonaws.com",
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, map[string]any{"target_type": "instance"})
	asg := indirectResourceEnvelope("f-asg", acct, region, "aws_autoscaling_group", "web-asg", asgARN, nil)
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-asg1", ec2ARN(acct, region, "i-asg1"), nil)
	posture := indirectPostureEnvelope("f-posture", acct, region, "i-asg1", false)

	rels := []facts.Envelope{
		indirectRelEnvelope("r-cf-waf", acct, "aws-global", "cloudfront_distribution_uses_waf_web_acl", cfARN, cfARN, wafARN, wafARN, "aws_wafv2_web_acl", nil),
		indirectRelEnvelope("r-lb-lis", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r-lis-tg", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r-asg-tg", acct, region, "autoscaling_group_attached_to_target_group", "web-asg", asgARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r-asg-ec2", acct, region, "autoscaling_group_contains_instance", "web-asg", asgARN, "i-asg1", ec2ARN(acct, region, "i-asg1"), "aws_ec2_instance", nil),
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     []facts.Envelope{cf, wafCF, alb, lis, tg, asg, ec2},
		RelationshipEnvelopes: rels,
		EC2PostureEnvelopes:   []facts.Envelope{posture},
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows error = %v", err)
	}
	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)
	var cfEdge map[string]any
	for _, edge := range got.EdgeRows {
		if edge["entry_point_uid"] == cfUID {
			cfEdge = edge
		}
	}
	if cfEdge == nil {
		t.Fatalf("expected cloudfront_origin edge to %s; got edges=%+v", cfUID, got.EdgeRows)
	}
	if cfEdge["exposure_mode"] != ExposureModeCloudFrontOrigin || cfEdge["waf_posture"] != WAFPostureProtectedL7 || cfEdge["origin_bypass_risk"] != true {
		t.Fatalf("cloudfront -> unguarded internet ALB must report origin_bypass_risk=true: %+v", cfEdge)
	}
	if len(got.NodeRows) != 1 || got.NodeRows[0]["entry_point_uid"] != cfUID || got.NodeRows[0]["origin_bypass_risk"] != true {
		t.Fatalf("expected node row pointing at CloudFront with bypass risk=true, got %+v", got.NodeRows)
	}
}

func TestExtractIndirectExposureNegativeInternalALBAndUnresolvedTGLink(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/int-alb/1234"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/int-alb/1234/abcd"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/int-tg/9999"
	)

	internalALB := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internal",
		"type":   "application",
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 80, "protocol": "HTTP"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, map[string]any{"target_type": "instance"})
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-int1", ec2ARN(acct, region, "i-int1"), nil)
	posture := indirectPostureEnvelope("f-posture", acct, region, "i-int1", false)

	internalRels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-int1", ec2ARN(acct, region, "i-int1"), "aws_ec2_instance", nil),
	}

	gotInternal, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     []facts.Envelope{internalALB, lis, tg, ec2},
		RelationshipEnvelopes: internalRels,
		EC2PostureEnvelopes:   []facts.Envelope{posture},
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows error = %v", err)
	}
	if len(gotInternal.EdgeRows) != 0 {
		t.Fatalf("internal-only ALB must emit 0 EXPOSED_VIA edges, got %+v", gotInternal.EdgeRows)
	}
	if len(gotInternal.NodeRows) != 1 || gotInternal.NodeRows[0]["indirectly_exposed"] != false || gotInternal.NodeRows[0]["state"] != IndirectExposureStateNotExposed {
		t.Fatalf("internal-only backend must record not_exposed, got %+v", gotInternal.NodeRows)
	}

	// Ambiguous / missing target-group-to-instance link on internet-facing ALB must never fabricate edges or nodes.
	publicALB := indirectResourceEnvelope("f-pub", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"})
	gotUnresolved, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes: []facts.Envelope{publicALB, lis, tg},
		RelationshipEnvelopes: []facts.Envelope{
			internalRels[0],
			internalRels[1],
			indirectRelEnvelope("r-missing", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-unscanned", ec2ARN(acct, region, "i-unscanned"), "aws_ec2_instance", nil),
		},
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows unresolved error = %v", err)
	}
	if len(gotUnresolved.EdgeRows) != 0 || len(gotUnresolved.NodeRows) != 0 || gotUnresolved.UnresolvedTargets == 0 {
		t.Fatalf("unscanned target must not fabricate edges/nodes and must count unresolved: %+v", gotUnresolved)
	}
}

func ec2ARN(acct, region, id string) string {
	return "arn:aws:ec2:" + region + ":" + acct + ":instance/" + id
}

func TestExtractIndirectExposurePermutationAndExtendedModes(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		nlbARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/net/pub-nlb/1234"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/net/pub-nlb/1234/abcd"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/nlb-tg/9999"
		apiID  = "api-123"
		rtID   = "api-123/routes/r1"
		intL   = "api-123/integrations/il"
		intV   = "api-123/integrations/iv"
		lmbARN = "arn:aws:lambda:us-east-1:111122223333:function:fn-1"
		vpcLnk = "vl-123"
	)

	resources := []facts.Envelope{
		indirectResourceEnvelope("f-nlb", acct, region, "aws_elbv2_load_balancer", nlbARN, nlbARN, map[string]any{"scheme": "internet-facing", "type": "network"}),
		indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 8443, "protocol": "TLS"}),
		indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, map[string]any{"target_type": "instance"}),
		indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-nlb1", ec2ARN(acct, region, "i-nlb1"), nil),
		indirectResourceEnvelope("f-api", acct, region, "aws_apigatewayv2_api", apiID, "", nil),
		indirectResourceEnvelope("f-rt", acct, region, "aws_apigatewayv2_route", rtID, "", nil),
		indirectResourceEnvelope("f-il", acct, region, "aws_apigatewayv2_integration", intL, "", nil),
		indirectResourceEnvelope("f-iv", acct, region, "aws_apigatewayv2_integration", intV, "", nil),
		indirectResourceEnvelope("f-lmb", acct, region, "aws_lambda_function", lmbARN, lmbARN, nil),
		indirectResourceEnvelope("f-vl", acct, region, "aws_apigatewayv2_vpc_link", vpcLnk, "", nil),
	}
	rels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", nlbARN, nlbARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-nlb1", ec2ARN(acct, region, "i-nlb1"), "aws_ec2_instance", nil),
		indirectRelEnvelope("r4", acct, region, "apigatewayv2_api_has_route", apiID, "", rtID, "", "aws_apigatewayv2_route", nil),
		indirectRelEnvelope("r5", acct, region, "apigatewayv2_route_uses_integration", rtID, "", intL, "", "aws_apigatewayv2_integration", nil),
		indirectRelEnvelope("r6", acct, region, "apigatewayv2_route_uses_integration", rtID, "", intV, "", "aws_apigatewayv2_integration", nil),
		indirectRelEnvelope("r7", acct, region, "apigatewayv2_integration_targets_lambda", intL, "", lmbARN, lmbARN, "aws_lambda_function", nil),
		indirectRelEnvelope("r8", acct, region, "apigatewayv2_integration_uses_vpc_link", intV, "", vpcLnk, "", "aws_apigatewayv2_vpc_link", nil),
	}
	postures := []facts.Envelope{indirectPostureEnvelope("f-p", acct, region, "i-nlb1", false)}

	forward, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     resources,
		RelationshipEnvelopes: rels,
		EC2PostureEnvelopes:   postures,
	})
	if err != nil {
		t.Fatalf("forward ExtractIndirectExposureRows error = %v", err)
	}
	revResources := slices.Clone(resources)
	slices.Reverse(revResources)
	revRels := slices.Clone(rels)
	slices.Reverse(revRels)
	reversed, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     revResources,
		RelationshipEnvelopes: revRels,
		EC2PostureEnvelopes:   postures,
	})
	if err != nil {
		t.Fatalf("reversed ExtractIndirectExposureRows error = %v", err)
	}
	if len(forward.EdgeRows) != 3 {
		t.Fatalf("expected 3 edges (nlb_target, apigw_lambda, apigw_vpc_link), got %+v", forward.EdgeRows)
	}
	modes := map[string]bool{}
	for _, edge := range forward.EdgeRows {
		modes[edge["exposure_mode"].(string)] = true
	}
	for _, want := range []string{ExposureModeNLBTarget, ExposureModeAPIGWLambda, ExposureModeAPIGWVPCLink} {
		if !modes[want] {
			t.Fatalf("missing exposure mode %q in %+v", want, forward.EdgeRows)
		}
	}
	if len(forward.EdgeRows) != len(reversed.EdgeRows) || len(forward.NodeRows) != len(reversed.NodeRows) {
		t.Fatalf("permutation count mismatch: %d/%d vs %d/%d", len(forward.EdgeRows), len(forward.NodeRows), len(reversed.EdgeRows), len(reversed.NodeRows))
	}
	for i := range forward.EdgeRows {
		if forward.EdgeRows[i]["backend_uid"] != reversed.EdgeRows[i]["backend_uid"] ||
			forward.EdgeRows[i]["entry_point_uid"] != reversed.EdgeRows[i]["entry_point_uid"] ||
			!slices.Equal(forward.EdgeRows[i]["via_uids"].([]string), reversed.EdgeRows[i]["via_uids"].([]string)) {
			t.Fatalf("edge %d differs across slice permutation:\nforward=%+v\nreversed=%+v", i, forward.EdgeRows[i], reversed.EdgeRows[i])
		}
	}
	if !reflect.DeepEqual(forward.NodeRows, reversed.NodeRows) {
		t.Fatalf("node rows differ across slice permutation:\nforward=%+v\nreversed=%+v", forward.NodeRows, reversed.NodeRows)
	}
}

func TestExtractIndirectExposureCloudFrontCustomOriginHeaderAndCloudflareWAF(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/CFGUARDED"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/guarded-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/guarded-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/guarded-tg/1"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/alb-waf/w1"
	)

	cf := indirectResourceEnvelope("f-cf", acct, "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"aliases": []any{"app.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb",
			"domain_name":         "guarded-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Verify"},
		}},
	})
	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internet-facing", "type": "application", "dns_name": "guarded-alb-1.us-east-1.elb.amazonaws.com",
	})
	albWAF := indirectResourceEnvelope("f-waf", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
		"scope": "REGIONAL", "has_l7_managed_rules": true,
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil)
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-guarded", ec2ARN(acct, region, "i-guarded"), nil)
	cfWAF := facts.Envelope{
		FactID: "f-cf-waf", ScopeID: "scope-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "cf-acc-1",
			"ruleset_id":           "rs-1",
			"name":                 "Managed WAF",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "app.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed_owasp"},
		},
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes: []facts.Envelope{cf, alb, albWAF, lis, tg, ec2},
		RelationshipEnvelopes: []facts.Envelope{
			indirectRelEnvelope("r0", acct, region, "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil),
			indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
			indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
			indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-guarded", ec2ARN(acct, region, "i-guarded"), "aws_ec2_instance", nil),
		},
		CloudflareEnvelopes: []facts.Envelope{cfWAF},
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows error = %v", err)
	}
	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)
	var cfEdge map[string]any
	for _, edge := range got.EdgeRows {
		if edge["entry_point_uid"] == cfUID {
			cfEdge = edge
		}
	}
	if cfEdge == nil {
		t.Fatalf("missing cloudfront edge: %+v", got.EdgeRows)
	}
	if cfEdge["waf_posture"] != WAFPostureProtectedL7 || cfEdge["origin_bypass_risk"] != false {
		t.Fatalf("guarded origin + Cloudflare WAF should be protected_l7 and bypass_risk=false, got %+v", cfEdge)
	}
}

func TestExtractIndirectExposureTargetHealthFiltering(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/health-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/health-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/health-tg/1"
	)

	resources := []facts.Envelope{
		indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"}),
		indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil),
		indirectResourceEnvelope("f-healthy", acct, region, "aws_ec2_instance", "i-healthy", ec2ARN(acct, region, "i-healthy"), nil),
		indirectResourceEnvelope("f-initial", acct, region, "aws_ec2_instance", "i-initial", ec2ARN(acct, region, "i-initial"), nil),
		indirectResourceEnvelope("f-empty", acct, region, "aws_ec2_instance", "i-empty", ec2ARN(acct, region, "i-empty"), nil),
		indirectResourceEnvelope("f-unhealthy", acct, region, "aws_ec2_instance", "i-unhealthy", ec2ARN(acct, region, "i-unhealthy"), nil),
		indirectResourceEnvelope("f-unused", acct, region, "aws_ec2_instance", "i-unused", ec2ARN(acct, region, "i-unused"), nil),
		indirectResourceEnvelope("f-draining", acct, region, "aws_ec2_instance", "i-draining", ec2ARN(acct, region, "i-draining"), nil),
		indirectResourceEnvelope("f-unavailable", acct, region, "aws_ec2_instance", "i-unavail", ec2ARN(acct, region, "i-unavail"), nil),
	}
	rels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r-healthy", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-healthy", ec2ARN(acct, region, "i-healthy"), "aws_ec2_instance", map[string]any{"health_state": "healthy"}),
		indirectRelEnvelope("r-initial", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-initial", ec2ARN(acct, region, "i-initial"), "aws_ec2_instance", map[string]any{"health_state": "initial"}),
		indirectRelEnvelope("r-empty", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-empty", ec2ARN(acct, region, "i-empty"), "aws_ec2_instance", nil),
		indirectRelEnvelope("r-unhealthy", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-unhealthy", ec2ARN(acct, region, "i-unhealthy"), "aws_ec2_instance", map[string]any{"health_state": " Unhealthy "}),
		indirectRelEnvelope("r-unused", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-unused", ec2ARN(acct, region, "i-unused"), "aws_ec2_instance", map[string]any{"health_state": "unused"}),
		indirectRelEnvelope("r-draining", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-draining", ec2ARN(acct, region, "i-draining"), "aws_ec2_instance", map[string]any{"health_state": "draining"}),
		indirectRelEnvelope("r-unavail", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-unavail", ec2ARN(acct, region, "i-unavail"), "aws_ec2_instance", map[string]any{"state": "unavailable"}),
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     resources,
		RelationshipEnvelopes: rels,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows error = %v", err)
	}
	gotBackends := map[string]bool{}
	for _, edge := range got.EdgeRows {
		gotBackends[edge["backend_uid"].(string)] = true
	}
	for _, wantID := range []string{"i-healthy", "i-initial", "i-empty"} {
		uid := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", wantID)
		if !gotBackends[uid] {
			t.Fatalf("expected admitted target %s in EXPOSED_VIA edges, got %+v", wantID, got.EdgeRows)
		}
	}
	for _, skipID := range []string{"i-unhealthy", "i-unused", "i-draining", "i-unavail"} {
		uid := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", skipID)
		if gotBackends[uid] {
			t.Fatalf("excluded target %s must NOT be marked exposed, got %+v", skipID, got.EdgeRows)
		}
	}
	if len(got.NodeRows) != 3 {
		t.Fatalf("expected 3 exposed node rows for admitted targets only, got %+v", got.NodeRows)
	}
	if got.SkippedUnhealthyTargets != 4 {
		t.Fatalf("SkippedUnhealthyTargets = %d, want 4", got.SkippedUnhealthyTargets)
	}
}

func TestExtractIndirectExposureASGInstanceIDsFallbackAndSupplement(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/asg-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/asg-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/asg-tg/1"
		asgARN = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/web-asg"
	)

	resources := []facts.Envelope{
		indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{"scheme": "internet-facing", "type": "application"}),
		indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil),
		indirectResourceEnvelope("f-asg", acct, region, "aws_autoscaling_group", asgARN, asgARN, map[string]any{
			"instance_ids": []any{"i-asg1", "i-asg2"},
		}),
		indirectResourceEnvelope("f-e1", acct, region, "aws_ec2_instance", "i-asg1", ec2ARN(acct, region, "i-asg1"), nil),
		indirectResourceEnvelope("f-e2", acct, region, "aws_ec2_instance", "i-asg2", ec2ARN(acct, region, "i-asg2"), nil),
	}
	rels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "autoscaling_group_attached_to_target_group", asgARN, asgARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		// Include one edge for i-asg1 to prove InstanceIDs supplements without duplicating i-asg1.
		indirectRelEnvelope("r4", acct, region, "autoscaling_group_contains_instance", asgARN, asgARN, "i-asg1", ec2ARN(acct, region, "i-asg1"), "aws_ec2_instance", nil),
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ResourceEnvelopes:     resources,
		RelationshipEnvelopes: rels,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows error = %v", err)
	}
	if len(got.EdgeRows) != 2 || len(got.NodeRows) != 2 {
		t.Fatalf("expected 2 ASG EC2 exposure edges and 2 node rows via edge + InstanceIDs fallback, got edges=%+v nodes=%+v", got.EdgeRows, got.NodeRows)
	}
}

func TestExtractIndirectExposureDeterministicNonInternetLBs(t *testing.T) {
	t.Parallel()

	const (
		acct      = "111122223333"
		region    = "us-east-1"
		unkALB1   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/unk-a/1"
		unkALB2   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/unk-z/2"
		lisUnk1   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/unk-a/1/l1"
		lisUnk2   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/unk-z/2/l1"
		tgUnk1    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/unk-tg-1/1"
		tgUnk2    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/unk-tg-2/2"
		intALB1   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/int-a/1"
		intALB2   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/int-z/2"
		lisInt1   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/int-a/1/l1"
		lisInt2   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/int-z/2/l1"
		tgInt1    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/int-tg-1/1"
		tgInt2    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/int-tg-2/2"
		intWAFARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/int-waf/w1"
	)

	resources := []facts.Envelope{
		indirectResourceEnvelope("f-unk-1", acct, region, "aws_elbv2_load_balancer", unkALB1, unkALB1, nil),
		indirectResourceEnvelope("f-unk-2", acct, region, "aws_elbv2_load_balancer", unkALB2, unkALB2, nil),
		indirectResourceEnvelope("f-l-u1", acct, region, "aws_elbv2_listener", lisUnk1, lisUnk1, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-l-u2", acct, region, "aws_elbv2_listener", lisUnk2, lisUnk2, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-t-u1", acct, region, "aws_elbv2_target_group", tgUnk1, tgUnk1, nil),
		indirectResourceEnvelope("f-t-u2", acct, region, "aws_elbv2_target_group", tgUnk2, tgUnk2, nil),
		indirectResourceEnvelope("f-ec2-unk", acct, region, "aws_ec2_instance", "i-unkboth", ec2ARN(acct, region, "i-unkboth"), nil),
		indirectResourceEnvelope("f-int-1", acct, region, "aws_elbv2_load_balancer", intALB1, intALB1, map[string]any{"scheme": "internal", "type": "application"}),
		indirectResourceEnvelope("f-int-2", acct, region, "aws_elbv2_load_balancer", intALB2, intALB2, map[string]any{"scheme": "internal", "type": "application"}),
		indirectResourceEnvelope("f-l-i1", acct, region, "aws_elbv2_listener", lisInt1, lisInt1, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-l-i2", acct, region, "aws_elbv2_listener", lisInt2, lisInt2, map[string]any{"port": 80, "protocol": "HTTP"}),
		indirectResourceEnvelope("f-t-i1", acct, region, "aws_elbv2_target_group", tgInt1, tgInt1, nil),
		indirectResourceEnvelope("f-t-i2", acct, region, "aws_elbv2_target_group", tgInt2, tgInt2, nil),
		indirectResourceEnvelope("f-waf-int", acct, region, "aws_wafv2_web_acl", intWAFARN, intWAFARN, map[string]any{"scope": "REGIONAL", "has_l7_managed_rules": true}),
		indirectResourceEnvelope("f-ec2-int", acct, region, "aws_ec2_instance", "i-intboth", ec2ARN(acct, region, "i-intboth"), nil),
	}
	rels := []facts.Envelope{
		indirectRelEnvelope("ru1", acct, region, "elbv2_load_balancer_has_listener", unkALB1, unkALB1, lisUnk1, lisUnk1, "aws_elbv2_listener", nil),
		indirectRelEnvelope("ru2", acct, region, "elbv2_load_balancer_has_listener", unkALB2, unkALB2, lisUnk2, lisUnk2, "aws_elbv2_listener", nil),
		indirectRelEnvelope("ru3", acct, region, "elbv2_listener_routes_to_target_group", lisUnk1, lisUnk1, tgUnk1, tgUnk1, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("ru4", acct, region, "elbv2_listener_routes_to_target_group", lisUnk2, lisUnk2, tgUnk2, tgUnk2, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("ru5", acct, region, "elbv2_target_group_targets_instance", tgUnk1, tgUnk1, "i-unkboth", ec2ARN(acct, region, "i-unkboth"), "aws_ec2_instance", nil),
		indirectRelEnvelope("ru6", acct, region, "elbv2_target_group_targets_instance", tgUnk2, tgUnk2, "i-unkboth", ec2ARN(acct, region, "i-unkboth"), "aws_ec2_instance", nil),
		indirectRelEnvelope("ri0", acct, region, "wafv2_web_acl_protects_resource", intWAFARN, intWAFARN, intALB1, intALB1, "aws_elbv2_load_balancer", nil),
		indirectRelEnvelope("ri1", acct, region, "elbv2_load_balancer_has_listener", intALB1, intALB1, lisInt1, lisInt1, "aws_elbv2_listener", nil),
		indirectRelEnvelope("ri2", acct, region, "elbv2_load_balancer_has_listener", intALB2, intALB2, lisInt2, lisInt2, "aws_elbv2_listener", nil),
		indirectRelEnvelope("ri3", acct, region, "elbv2_listener_routes_to_target_group", lisInt1, lisInt1, tgInt1, tgInt1, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("ri4", acct, region, "elbv2_listener_routes_to_target_group", lisInt2, lisInt2, tgInt2, tgInt2, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("ri5", acct, region, "elbv2_target_group_targets_instance", tgInt1, tgInt1, "i-intboth", ec2ARN(acct, region, "i-intboth"), "aws_ec2_instance", nil),
		indirectRelEnvelope("ri6", acct, region, "elbv2_target_group_targets_instance", tgInt2, tgInt2, "i-intboth", ec2ARN(acct, region, "i-intboth"), "aws_ec2_instance", nil),
	}

	unkUID1 := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_load_balancer", unkALB1)
	unkUID2 := cloudjoin.CloudResourceUID(acct, region, "aws_elbv2_load_balancer", unkALB2)
	smallestUnknownUID := min(unkUID1, unkUID2)
	intBackendUID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", "i-intboth")
	unkBackendUID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", "i-unkboth")

	revResources := slices.Clone(resources)
	slices.Reverse(revResources)
	revRels := slices.Clone(rels)
	slices.Reverse(revRels)

	for run := 0; run < 20; run++ {
		got, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ResourceEnvelopes:     resources,
			RelationshipEnvelopes: rels,
		})
		if err != nil {
			t.Fatalf("ExtractIndirectExposureRows error = %v", err)
		}
		gotRev, err := ExtractIndirectExposureRows(IndirectExposureInput{
			ResourceEnvelopes:     revResources,
			RelationshipEnvelopes: revRels,
		})
		if err != nil {
			t.Fatalf("reversed ExtractIndirectExposureRows error = %v", err)
		}
		if !reflect.DeepEqual(got.NodeRows, gotRev.NodeRows) {
			t.Fatalf("run %d: reversed node rows mismatch:\nforward=%+v\nreversed=%+v", run, got.NodeRows, gotRev.NodeRows)
		}
		for _, row := range got.NodeRows {
			switch row["uid"] {
			case unkBackendUID:
				if row["entry_point_uid"] != smallestUnknownUID {
					t.Fatalf("run %d: unknown entry_point_uid = %v, want deterministic %s", run, row["entry_point_uid"], smallestUnknownUID)
				}
			case intBackendUID:
				if row["waf_posture"] != WAFPostureProtectedL7 {
					t.Fatalf("run %d: internal waf_posture = %v, want merged %s (intALB1 has WAF, intALB2 has no_waf)", run, row["waf_posture"], WAFPostureProtectedL7)
				}
			}
		}
	}
}

func TestExtractIndirectExposureFromMixedWiresCloudflareEnvelopes(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/CFMIXED1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/mix-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/mix-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/mix-tg/1"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/mix-waf/w1"
	)

	cf := indirectResourceEnvelope("f-cf", acct, "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"aliases": []any{"mixed.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb",
			"domain_name":         "mix-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Verify"},
		}},
	})
	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internet-facing", "type": "application", "dns_name": "mix-alb-1.us-east-1.elb.amazonaws.com",
	})
	albWAF := indirectResourceEnvelope("f-waf", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
		"scope": "REGIONAL", "has_l7_managed_rules": true,
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil)
	ec2Posture := indirectPostureEnvelope("f-p", acct, region, "i-mixed1", false)
	cfWAF := facts.Envelope{
		FactID: "f-cf-waf", ScopeID: "cloudflare:acc-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "acc-1",
			"ruleset_id":           "rs-1",
			"name":                 "Managed WAF",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "mixed.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}
	resEnvs := []facts.Envelope{alb, albWAF, lis, tg}
	rels := []facts.Envelope{
		indirectRelEnvelope("r0", acct, region, "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil),
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-mixed1", ec2ARN(acct, region, "i-mixed1"), "aws_ec2_instance", nil),
	}
	allEnvs := append([]facts.Envelope{ec2Posture, cfWAF}, resEnvs...)
	got, err := ExtractIndirectExposureFromMixed("scope-1", "gen-1", resEnvs, []facts.Envelope{cf}, rels, allEnvs)
	if err != nil {
		t.Fatalf("ExtractIndirectExposureFromMixed() error = %v", err)
	}
	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)
	for _, edge := range got.EdgeRows {
		if edge["entry_point_uid"] == cfUID {
			if edge["waf_posture"] != WAFPostureProtectedL7 || edge["origin_bypass_risk"] != false {
				t.Fatalf("unexpected mixed CloudFront edge: %+v", edge)
			}
			return
		}
	}
	t.Fatalf("missing CloudFront edge from ExtractIndirectExposureFromMixed: %+v", got.EdgeRows)
}

type stubCrossScopeExposureLoaders struct {
	globalRes cloudjoin.GlobalExposureTargetResult
	globalErr error
	cfRes     cloudjoin.CloudflareWAFRulesetResult
	cfErr     error
}

func (s stubCrossScopeExposureLoaders) LoadGlobalExposureTargets(_ context.Context, _, _ string) (cloudjoin.GlobalExposureTargetResult, error) {
	return s.globalRes, s.globalErr
}

func (s stubCrossScopeExposureLoaders) LoadCloudflareWAFRulesets(_ context.Context) (cloudjoin.CloudflareWAFRulesetResult, error) {
	return s.cfRes, s.cfErr
}

func TestExtractIndirectExposureCloudflareWAFTruncatedEmitsUnknown(t *testing.T) {
	const (
		acct       = "111122223333"
		region     = "us-east-1"
		cfUnmatch  = "arn:aws:cloudfront::111122223333:distribution/CFUNMATCH"
		cfMatch    = "arn:aws:cloudfront::111122223333:distribution/CFMATCH"
		albARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/trunc-alb/1"
		lisARN     = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/trunc-alb/1/l1"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/trunc-tg/1"
		backendID  = "i-trunc1"
		backendARN = "arn:aws:ec2:us-east-1:111122223333:instance/i-trunc1"
	)

	cfUnmatched := indirectResourceEnvelope("f-cf-unmatched", acct, "aws-global", "aws_cloudfront_distribution", cfUnmatch, cfUnmatch, map[string]any{
		"enabled": true,
		"aliases": []any{"unmatched.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb",
			"domain_name":         "trunc-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Verify"},
		}},
	})
	cfMatched := indirectResourceEnvelope("f-cf-matched", acct, "aws-global", "aws_cloudfront_distribution", cfMatch, cfMatch, map[string]any{
		"enabled": true,
		"aliases": []any{"matched.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb",
			"domain_name":         "trunc-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Verify"},
		}},
	})
	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internet-facing", "type": "application", "dns_name": "trunc-alb-1.us-east-1.elb.amazonaws.com",
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil)
	ec2Posture := indirectPostureEnvelope("f-p", acct, region, backendID, false)
	cfWAFMatched := facts.Envelope{
		FactID: "f-cf-waf", ScopeID: "cloudflare:acc-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "acc-1",
			"ruleset_id":           "rs-1",
			"name":                 "Matched WAF",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "matched.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}
	resEnvs := []facts.Envelope{alb, lis, tg}
	rels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, backendID, backendARN, "aws_ec2_instance", nil),
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:                "aws:111122223333:us-east-1:elbv2",
		GenerationID:           "gen-1",
		ResourceEnvelopes:      resEnvs,
		SiblingResources:       []facts.Envelope{cfUnmatched, cfMatched},
		RelationshipEnvelopes:  rels,
		EC2PostureEnvelopes:    []facts.Envelope{ec2Posture},
		CloudflareEnvelopes:    []facts.Envelope{cfWAFMatched},
		CloudflareWAFTruncated: true,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
	}
	if !got.CloudflareWAFTruncated {
		t.Fatal("CloudflareWAFTruncated = false, want true")
	}

	cfUnmatchedUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfUnmatch)
	cfMatchedUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfMatch)
	byEntry := make(map[string]map[string]any, len(got.EdgeRows))
	for _, edge := range got.EdgeRows {
		if uid, ok := edge["entry_point_uid"].(string); ok {
			byEntry[uid] = edge
		}
	}
	if edge := byEntry[cfUnmatchedUID]; edge == nil || edge["waf_posture"] != WAFPostureUnknown {
		t.Fatalf("truncated unmatched CloudFront edge = %+v, want waf_posture=%q (never %q)", edge, WAFPostureUnknown, WAFPostureNoWAF)
	}
	if edge := byEntry[cfMatchedUID]; edge == nil || edge["waf_posture"] != WAFPostureProtectedL7 {
		t.Fatalf("matched CloudFront edge = %+v, want waf_posture=%q", edge, WAFPostureProtectedL7)
	}

	// Verify ExtractIndirectExposureWithCrossScope propagates truncation flags and logs structured warnings.
	logBuf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn})
	})

	crossRes, err := ExtractIndirectExposureWithCrossScope(context.Background(), CrossScopeIndirectExposureInput{
		ScopeID:               "aws:111122223333:us-east-1:elbv2",
		GenerationID:          "gen-1",
		ResourceEnvelopes:     resEnvs,
		RelationshipEnvelopes: rels,
		AllEnvelopes:          append([]facts.Envelope{ec2Posture}, resEnvs...),
		GlobalExposureTargets: stubCrossScopeExposureLoaders{
			globalRes: cloudjoin.GlobalExposureTargetResult{
				Envelopes: []facts.Envelope{cfUnmatched},
				Truncated: true,
			},
		},
		CloudflareWAF: stubCrossScopeExposureLoaders{
			cfRes: cloudjoin.CloudflareWAFRulesetResult{
				Envelopes: []facts.Envelope{cfWAFMatched},
				Truncated: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureWithCrossScope() error = %v", err)
	}
	if !crossRes.GlobalExposureTruncated || !crossRes.CloudflareWAFTruncated {
		t.Fatalf("expected both truncation flags true, got %+v", crossRes)
	}
	for _, edge := range crossRes.EdgeRows {
		if edge["entry_point_uid"] == cfUnmatchedUID && edge["waf_posture"] != WAFPostureUnknown {
			t.Fatalf("cross-scope truncated CloudFront edge = %+v, want waf_posture=%q", edge, WAFPostureUnknown)
		}
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "aws-global indirect exposure target lookup truncated") ||
		!strings.Contains(logged, "cloudflare waf ruleset lookup truncated") {
		t.Fatalf("expected structured truncation warnings, got logs:\n%s", logged)
	}

	// Verify nil loaders with relevant resources emit structured warnings rather than silent degradation.
	logBuf.Reset()
	if _, err := ExtractIndirectExposureWithCrossScope(context.Background(), CrossScopeIndirectExposureInput{
		ScopeID:               "aws:111122223333:us-east-1:elbv2",
		GenerationID:          "gen-1",
		ResourceEnvelopes:     append([]facts.Envelope{cfUnmatched}, resEnvs...),
		RelationshipEnvelopes: rels,
		AllEnvelopes:          append([]facts.Envelope{ec2Posture}, resEnvs...),
	}); err != nil {
		t.Fatalf("ExtractIndirectExposureWithCrossScope(nil loaders) error = %v", err)
	}
	loggedNil := logBuf.String()
	if !strings.Contains(loggedNil, "global target loader not wired") ||
		!strings.Contains(loggedNil, "cloudflare waf loader not wired") {
		t.Fatalf("expected structured nil-loader warnings, got logs:\n%s", loggedNil)
	}
}

type recordingOrderIndirectWriter struct {
	events            []string
	writeEdgeGen      string
	writeNodeGen      string
	retractEdgeG      string
	retractScopeEdgeG string
	retractNodeG      string
	retractScopeNodeG string
	writeEdgeErr      error
}

func (w *recordingOrderIndirectWriter) WriteIndirectExposureEdges(_ context.Context, _ []map[string]any, _, genID, _ string) error {
	w.events = append(w.events, "write_edges")
	w.writeEdgeGen = genID
	return w.writeEdgeErr
}

func (w *recordingOrderIndirectWriter) RetractIndirectExposureEdges(_ context.Context, _ []string, genID, _ string) error {
	w.events = append(w.events, "retract_edges")
	w.retractEdgeG = genID
	return nil
}

func (w *recordingOrderIndirectWriter) RetractScopeIndirectExposureEdges(_ context.Context, _ []string, genID, _ string) error {
	w.events = append(w.events, "retract_scope_edges")
	w.retractScopeEdgeG = genID
	return nil
}

func (w *recordingOrderIndirectWriter) WriteIndirectExposureNodes(_ context.Context, _ []map[string]any, _, genID, _ string) error {
	w.events = append(w.events, "write_nodes")
	w.writeNodeGen = genID
	return nil
}

func (w *recordingOrderIndirectWriter) RetractIndirectExposureNodes(_ context.Context, _ []string, genID, _ string) error {
	w.events = append(w.events, "retract_nodes")
	w.retractNodeG = genID
	return nil
}

func (w *recordingOrderIndirectWriter) RetractScopeIndirectExposureNodes(_ context.Context, _ []string, genID, _ string) error {
	w.events = append(w.events, "retract_scope_nodes")
	w.retractScopeNodeG = genID
	return nil
}

func TestCommitIndirectExposureWriteThenRetractOrderAndEmptySweep(t *testing.T) {
	t.Parallel()

	sampleRes := IndirectExposureResult{
		EdgeRows: []map[string]any{{"backend_uid": "b1", "entry_point_uid": "e1"}},
		NodeRows: []map[string]any{{"uid": "b1"}},
	}

	w := &recordingOrderIndirectWriter{}
	if err := CommitIndirectExposure(context.Background(), w, "scope-1", "gen-2", false, false, sampleRes); err != nil {
		t.Fatalf("CommitIndirectExposure() error = %v", err)
	}
	wantOrder := []string{"write_edges", "write_nodes", "retract_edges", "retract_nodes"}
	if !slices.Equal(w.events, wantOrder) {
		t.Fatalf("CommitIndirectExposure order = %v, want %v", w.events, wantOrder)
	}
	if w.writeEdgeGen != "gen-2" || w.writeNodeGen != "gen-2" || w.retractEdgeG != "gen-2" || w.retractNodeG != "gen-2" {
		t.Fatalf("generation IDs = (%q, %q, %q, %q), want all gen-2", w.writeEdgeGen, w.writeNodeGen, w.retractEdgeG, w.retractNodeG)
	}

	// Write failure must abort BEFORE retracting prior-generation rows.
	wErr := &recordingOrderIndirectWriter{writeEdgeErr: errors.New("edge write failed")}
	if err := CommitIndirectExposure(context.Background(), wErr, "scope-1", "gen-2", false, false, sampleRes); err == nil {
		t.Fatal("expected error when WriteIndirectExposureEdges fails")
	}
	if !slices.Equal(wErr.events, []string{"write_edges"}) {
		t.Fatalf("events after write error = %v, want [write_edges] (no retract on failed write)", wErr.events)
	}

	// Empty generation still retracts stale prior-generation rows.
	wEmpty := &recordingOrderIndirectWriter{}
	if err := CommitIndirectExposure(context.Background(), wEmpty, "scope-1", "gen-3", false, false, IndirectExposureResult{}); err != nil {
		t.Fatalf("CommitIndirectExposure(empty) error = %v", err)
	}
	if !slices.Equal(wEmpty.events, []string{"retract_edges", "retract_nodes"}) {
		t.Fatalf("empty gen events = %v, want [retract_edges retract_nodes]", wEmpty.events)
	}
}

func TestCommitIndirectExposureSameGenRefreshRetractsScopeBeforeWrite(t *testing.T) {
	t.Parallel()

	sampleRes := IndirectExposureResult{
		EdgeRows: []map[string]any{{"backend_uid": "b1", "entry_point_uid": "e1"}},
		NodeRows: []map[string]any{{"uid": "b1"}},
	}

	w := &recordingOrderIndirectWriter{}
	if err := CommitIndirectExposure(context.Background(), w, "scope-1", "gen-1", false, true, sampleRes); err != nil {
		t.Fatalf("CommitIndirectExposure(sameGenRefresh=true) error = %v", err)
	}
	wantOrder := []string{"retract_scope_edges", "retract_scope_nodes", "write_edges", "write_nodes"}
	if !slices.Equal(w.events, wantOrder) {
		t.Fatalf("sameGenRefresh order = %v, want %v", w.events, wantOrder)
	}
	if w.retractScopeEdgeG != "gen-1" || w.retractScopeNodeG != "gen-1" {
		t.Fatalf("retract scope generation IDs = (%q, %q), want (gen-1, gen-1)", w.retractScopeEdgeG, w.retractScopeNodeG)
	}

	// Same-generation shrink to zero still runs scope-wide retract cleanly.
	wEmpty := &recordingOrderIndirectWriter{}
	if err := CommitIndirectExposure(context.Background(), wEmpty, "scope-1", "gen-1", false, true, IndirectExposureResult{}); err != nil {
		t.Fatalf("CommitIndirectExposure(sameGenRefresh=true, empty) error = %v", err)
	}
	if !slices.Equal(wEmpty.events, []string{"retract_scope_edges", "retract_scope_nodes"}) {
		t.Fatalf("sameGenRefresh empty events = %v, want [retract_scope_edges retract_scope_nodes]", wEmpty.events)
	}
}

func TestIndexCloudflareEnvelopesManagedL7Classification(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/CFWAFCLASS"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/cf-waf-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/cf-waf-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/cf-waf-tg/1"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:regional/webacl/alb-waf/w1"
	)

	cf := indirectResourceEnvelope("f-cf", acct, "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, map[string]any{
		"enabled": true,
		"aliases": []any{"app.example.com"},
		"origins": []any{map[string]any{
			"id":                  "alb",
			"domain_name":         "cf-waf-alb-1.us-east-1.elb.amazonaws.com",
			"custom_header_names": []any{"X-Origin-Verify"},
		}},
	})
	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internet-facing", "type": "application", "dns_name": "cf-waf-alb-1.us-east-1.elb.amazonaws.com",
	})
	albWAF := indirectResourceEnvelope("f-waf", acct, region, "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
		"scope": "REGIONAL", "has_l7_managed_rules": true,
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil)
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-cfwaf1", ec2ARN(acct, region, "i-cfwaf1"), nil)
	rels := []facts.Envelope{
		indirectRelEnvelope("r0", acct, region, "wafv2_web_acl_protects_resource", wafARN, wafARN, albARN, albARN, "aws_elbv2_load_balancer", nil),
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-cfwaf1", ec2ARN(acct, region, "i-cfwaf1"), "aws_ec2_instance", nil),
	}

	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)

	cases := []struct {
		name        string
		payload     map[string]any
		wantPosture string
	}{
		{
			name: "custom ruleset with rule_count and enabled_rule_count is NOT protected_l7",
			payload: map[string]any{
				"account_id":         "cf-acc-1",
				"ruleset_id":         "rs-custom",
				"name":               "Custom Rules",
				"kind":               "zone",
				"phase":              "http_request_firewall_custom",
				"zone_name":          "app.example.com",
				"enabled":            true,
				"rule_count":         int32(5),
				"enabled_rule_count": int32(5),
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
		{
			name: "rate-limit ruleset with active rules is NOT protected_l7",
			payload: map[string]any{
				"account_id":         "cf-acc-1",
				"ruleset_id":         "rs-ratelimit",
				"name":               "Rate Limit",
				"kind":               "zone",
				"phase":              "http_ratelimit",
				"zone_name":          "app.example.com",
				"enabled":            true,
				"rule_count":         int32(3),
				"enabled_rule_count": int32(3),
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
		{
			name: "ruleset with managed_ruleset_refs is protected_l7",
			payload: map[string]any{
				"account_id":           "cf-acc-1",
				"ruleset_id":           "rs-exec-managed",
				"name":                 "Zone Entrypoint",
				"kind":                 "zone",
				"phase":                "http_request_firewall_managed",
				"zone_name":            "app.example.com",
				"enabled":              true,
				"managed_ruleset_refs": []any{"efb7b8c949ac4650a09736fc376e9aee"},
			},
			wantPosture: WAFPostureProtectedL7,
		},
		{
			name: "whitespace-only managed_ruleset_refs on custom ruleset is NOT protected_l7",
			payload: map[string]any{
				"account_id":           "cf-acc-1",
				"ruleset_id":           "rs-blank-ref",
				"name":                 "Custom Blank Ref",
				"kind":                 "zone",
				"phase":                "http_request_firewall_custom",
				"zone_name":            "app.example.com",
				"enabled":              true,
				"rule_count":           int32(2),
				"enabled_rule_count":   int32(2),
				"managed_ruleset_refs": []any{"   ", ""},
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
		{
			name: "managed-phase ruleset with enabled_rule_count > 0 is protected_l7",
			payload: map[string]any{
				"account_id":         "cf-acc-1",
				"ruleset_id":         "rs-managed-count",
				"name":               "Managed Phase",
				"kind":               "zone",
				"phase":              "http_request_firewall_managed",
				"zone_name":          "app.example.com",
				"enabled":            true,
				"enabled_rule_count": int32(1),
			},
			wantPosture: WAFPostureProtectedL7,
		},
		{
			name: "managed-kind ruleset with enabled rule summary is protected_l7",
			payload: map[string]any{
				"account_id": "cf-acc-1",
				"ruleset_id": "rs-managed-kind",
				"name":       "Managed Kind",
				"kind":       "managed",
				"phase":      "http_request_firewall_custom",
				"zone_name":  "app.example.com",
				"enabled":    true,
				"rule_summaries": []any{
					map[string]any{"rule_id": "r1", "action": "block", "enabled": true},
				},
			},
			wantPosture: WAFPostureProtectedL7,
		},
		{
			name: "managed-phase ruleset with enabled_rule_count == 0 and no managed_ruleset_refs is waf_no_l7_rules",
			payload: map[string]any{
				"account_id":         "cf-acc-1",
				"ruleset_id":         "rs-managed-zero",
				"name":               "Managed Zero Enabled",
				"kind":               "zone",
				"phase":              "http_request_firewall_managed",
				"zone_name":          "app.example.com",
				"enabled":            true,
				"rule_count":         int32(4),
				"enabled_rule_count": int32(0),
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
		{
			name: "disabled managed ruleset is ignored leaving no_waf",
			payload: map[string]any{
				"account_id":           "cf-acc-1",
				"ruleset_id":           "rs-disabled",
				"name":                 "Disabled Managed",
				"kind":                 "managed",
				"phase":                "http_request_firewall_managed",
				"zone_name":            "app.example.com",
				"enabled":              false,
				"managed_ruleset_refs": []any{"efb7b8c949ac4650a09736fc376e9aee"},
			},
			wantPosture: WAFPostureNoWAF,
		},
		{
			name: "managed_ruleset_refs non-empty with enabled_rule_count == 0 is waf_no_l7_rules",
			payload: map[string]any{
				"account_id":           "cf-acc-1",
				"ruleset_id":           "rs-refs-zero-enabled",
				"name":                 "Refs Zero Enabled",
				"kind":                 "zone",
				"phase":                "http_request_firewall_managed",
				"zone_name":            "app.example.com",
				"enabled":              true,
				"rule_count":           int32(2),
				"enabled_rule_count":   int32(0),
				"managed_ruleset_refs": []any{"efb7b8c949ac4650a09736fc376e9aee"},
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
		{
			name: "managed_ruleset_refs non-empty with all-disabled rule_summaries is waf_no_l7_rules",
			payload: map[string]any{
				"account_id":           "cf-acc-1",
				"ruleset_id":           "rs-refs-all-disabled-summaries",
				"name":                 "Refs Disabled Summaries",
				"kind":                 "zone",
				"phase":                "http_request_firewall_managed",
				"zone_name":            "app.example.com",
				"enabled":              true,
				"managed_ruleset_refs": []any{"efb7b8c949ac4650a09736fc376e9aee"},
				"rule_summaries": []any{
					map[string]any{"rule_id": "r1", "action": "execute", "enabled": false},
					map[string]any{"rule_id": "r2", "action": "block", "enabled": false},
				},
			},
			wantPosture: WAFPostureWAFNoL7Rules,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfWAF := facts.Envelope{
				FactID: "f-cf-waf", ScopeID: "cloudflare:cf-acc-1", GenerationID: "gen-1",
				FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
				Payload: tc.payload,
			}
			got, err := ExtractIndirectExposureRows(IndirectExposureInput{
				ResourceEnvelopes:     []facts.Envelope{cf, alb, albWAF, lis, tg, ec2},
				RelationshipEnvelopes: rels,
				CloudflareEnvelopes:   []facts.Envelope{cfWAF},
			})
			if err != nil {
				t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
			}
			var cfEdge map[string]any
			for _, edge := range got.EdgeRows {
				if edge["entry_point_uid"] == cfUID {
					cfEdge = edge
					break
				}
			}
			if cfEdge == nil {
				t.Fatalf("missing cloudfront edge in %+v", got.EdgeRows)
			}
			if cfEdge["waf_posture"] != tc.wantPosture {
				t.Fatalf("waf_posture = %v, want %s (edge=%+v)", cfEdge["waf_posture"], tc.wantPosture, cfEdge)
			}
		})
	}
}

func TestExtractIndirectExposureCrossSliceInternalALBNeverClobbersSiblingBackend(t *testing.T) {
	t.Parallel()

	const (
		acct        = "111122223333"
		region      = "us-east-1"
		elbv2Scope  = "aws:111122223333:us-east-1:elbv2"
		lambdaScope = "aws:111122223333:us-east-1:lambda"
		intALBARN   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/int-alb/1"
		intLisARN   = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/int-alb/1/l1"
		sibTGARN    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/sib-tg/1"
		locTGARN    = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/loc-tg/1"
		sibLmbARN   = "arn:aws:lambda:us-east-1:111122223333:function:sib-fn"
		locLmbARN   = "arn:aws:lambda:us-east-1:111122223333:function:loc-fn"
		locEC2ID    = "i-local-1"
	)

	scopedRes := func(scopeID, factID, resType, resID, arn string, attrs map[string]any) facts.Envelope {
		env := indirectResourceEnvelope(factID, acct, region, resType, resID, arn, attrs)
		env.ScopeID = scopeID
		return env
	}
	scopedRel := func(scopeID, factID, relType, srcID, srcARN, dstID, dstARN, dstType string) facts.Envelope {
		env := indirectRelEnvelope(factID, acct, region, relType, srcID, srcARN, dstID, dstARN, dstType, nil)
		env.ScopeID = scopeID
		return env
	}

	intALB := scopedRes(elbv2Scope, "f-int-alb", "aws_elbv2_load_balancer", intALBARN, intALBARN, map[string]any{
		"scheme": "internal", "type": "application",
	})
	intLis := scopedRes(elbv2Scope, "f-int-lis", "aws_elbv2_listener", intLisARN, intLisARN, map[string]any{"port": 80, "protocol": "HTTP"})
	sibTG := scopedRes(elbv2Scope, "f-sib-tg", "aws_elbv2_target_group", sibTGARN, sibTGARN, nil)
	locTG := scopedRes(elbv2Scope, "f-loc-tg", "aws_elbv2_target_group", locTGARN, locTGARN, nil)
	localEC2 := scopedRes(elbv2Scope, "f-loc-ec2", "aws_ec2_instance", locEC2ID, ec2ARN(acct, region, locEC2ID), nil)
	localLambda := scopedRes(elbv2Scope, "f-loc-lmb", "aws_lambda_function", locLmbARN, locLmbARN, nil)
	siblingLambda := scopedRes(lambdaScope, "f-sib-lmb", "aws_lambda_function", sibLmbARN, sibLmbARN, nil)

	rels := []facts.Envelope{
		scopedRel(elbv2Scope, "r1", "elbv2_load_balancer_has_listener", intALBARN, intALBARN, intLisARN, intLisARN, "aws_elbv2_listener"),
		scopedRel(elbv2Scope, "r2", "elbv2_listener_routes_to_target_group", intLisARN, intLisARN, sibTGARN, sibTGARN, "aws_elbv2_target_group"),
		scopedRel(elbv2Scope, "r3", "elbv2_listener_routes_to_target_group", intLisARN, intLisARN, locTGARN, locTGARN, "aws_elbv2_target_group"),
		scopedRel(elbv2Scope, "r4", "elbv2_target_group_targets_instance", sibTGARN, sibTGARN, sibLmbARN, sibLmbARN, "aws_lambda_function"),
		scopedRel(elbv2Scope, "r5", "elbv2_target_group_targets_instance", locTGARN, locTGARN, locEC2ID, ec2ARN(acct, region, locEC2ID), "aws_ec2_instance"),
		scopedRel(elbv2Scope, "r6", "elbv2_target_group_targets_instance", locTGARN, locTGARN, locLmbARN, locLmbARN, "aws_lambda_function"),
	}

	got, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:               elbv2Scope,
		GenerationID:          "gen-1",
		ResourceEnvelopes:     []facts.Envelope{intALB, intLis, sibTG, locTG, localEC2, localLambda},
		SiblingResources:      []facts.Envelope{siblingLambda},
		RelationshipEnvelopes: rels,
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
	}
	if len(got.EdgeRows) != 0 {
		t.Fatalf("internal ALB must emit 0 EXPOSED_VIA edges, got %+v", got.EdgeRows)
	}

	sibLambdaUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", sibLmbARN)
	localEC2UID := cloudjoin.CloudResourceUID(acct, region, "aws_ec2_instance", locEC2ID)
	localLambdaUID := cloudjoin.CloudResourceUID(acct, region, "aws_lambda_function", locLmbARN)
	nodeByUID := make(map[string]map[string]any, len(got.NodeRows))
	for _, row := range got.NodeRows {
		nodeByUID[row["uid"].(string)] = row
	}
	if _, clobbered := nodeByUID[sibLambdaUID]; clobbered {
		t.Fatalf("cross-slice internal ALB must emit 0 not_exposed node rows for sibling %s, got %+v", sibLambdaUID, nodeByUID[sibLambdaUID])
	}
	for _, localUID := range []string{localEC2UID, localLambdaUID} {
		if locRow, ok := nodeByUID[localUID]; !ok || locRow["indirectly_exposed"] != false || locRow["state"] != IndirectExposureStateNotExposed {
			t.Fatalf("same-slice internal ALB must still emit not_exposed for local backend %s, got %+v", localUID, got.NodeRows)
		}
	}

	// Internet-facing ALB targeting the same cross-slice sibling Lambda still emits EXPOSED_VIA + indirectly_exposed=true.
	pubALB := scopedRes(elbv2Scope, "f-pub-alb", "aws_elbv2_load_balancer", intALBARN, intALBARN, map[string]any{
		"scheme": "internet-facing", "type": "application",
	})
	gotPub, err := ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:               elbv2Scope,
		GenerationID:          "gen-1",
		ResourceEnvelopes:     []facts.Envelope{pubALB, intLis, sibTG},
		SiblingResources:      []facts.Envelope{siblingLambda},
		RelationshipEnvelopes: rels[:4],
	})
	if err != nil {
		t.Fatalf("ExtractIndirectExposureRows(public) error = %v", err)
	}
	if len(gotPub.EdgeRows) != 1 || len(gotPub.NodeRows) != 1 ||
		gotPub.NodeRows[0]["uid"] != sibLambdaUID || gotPub.NodeRows[0]["indirectly_exposed"] != true {
		t.Fatalf("internet-facing ALB targeting cross-slice sibling must still emit EXPOSED_VIA + indirectly_exposed=true, got edges=%+v nodes=%+v",
			gotPub.EdgeRows, gotPub.NodeRows)
	}
}

func TestCloudFrontWAFPostureAliasOrderAndAWSWAFMerge(t *testing.T) {
	t.Parallel()

	const (
		acct   = "111122223333"
		region = "us-east-1"
		cfARN  = "arn:aws:cloudfront::111122223333:distribution/CFMERGE1"
		albARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:loadbalancer/app/merge-alb/1"
		lisARN = "arn:aws:elasticloadbalancing:us-east-1:111122223333:listener/app/merge-alb/1/l1"
		tgARN  = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/merge-tg/1"
		wafARN = "arn:aws:wafv2:us-east-1:111122223333:global/webacl/cf-no-l7/w1"
	)

	alb := indirectResourceEnvelope("f-alb", acct, region, "aws_elbv2_load_balancer", albARN, albARN, map[string]any{
		"scheme": "internet-facing", "type": "application", "dns_name": "merge-alb-1.us-east-1.elb.amazonaws.com",
	})
	lis := indirectResourceEnvelope("f-lis", acct, region, "aws_elbv2_listener", lisARN, lisARN, map[string]any{"port": 443, "protocol": "HTTPS"})
	tg := indirectResourceEnvelope("f-tg", acct, region, "aws_elbv2_target_group", tgARN, tgARN, nil)
	ec2 := indirectResourceEnvelope("f-ec2", acct, region, "aws_ec2_instance", "i-merge1", ec2ARN(acct, region, "i-merge1"), nil)
	awsWAFNoL7 := indirectResourceEnvelope("f-awswaf", acct, "aws-global", "aws_wafv2_web_acl", wafARN, wafARN, map[string]any{
		"scope":                "CLOUDFRONT",
		"has_l7_managed_rules": false,
	})
	baseRels := []facts.Envelope{
		indirectRelEnvelope("r1", acct, region, "elbv2_load_balancer_has_listener", albARN, albARN, lisARN, lisARN, "aws_elbv2_listener", nil),
		indirectRelEnvelope("r2", acct, region, "elbv2_listener_routes_to_target_group", lisARN, lisARN, tgARN, tgARN, "aws_elbv2_target_group", nil),
		indirectRelEnvelope("r3", acct, region, "elbv2_target_group_targets_instance", tgARN, tgARN, "i-merge1", ec2ARN(acct, region, "i-merge1"), "aws_ec2_instance", nil),
	}
	cfWAFNoL7 := facts.Envelope{
		FactID: "f-cf-nol7", ScopeID: "cloudflare:acc-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":         "acc-1",
			"ruleset_id":         "rs-nol7",
			"name":               "Custom Only",
			"kind":               "zone",
			"phase":              "http_request_firewall_custom",
			"zone_name":          "nol7.example.com",
			"enabled":            true,
			"enabled_rule_count": int32(2),
		},
	}
	cfWAFProtected := facts.Envelope{
		FactID: "f-cf-prot", ScopeID: "cloudflare:acc-1", GenerationID: "gen-1", FactKind: "cloudflare_waf_ruleset", SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"account_id":           "acc-1",
			"ruleset_id":           "rs-prot",
			"name":                 "Managed L7",
			"kind":                 "zone",
			"phase":                "http_request_firewall_managed",
			"zone_name":            "prot.example.com",
			"enabled":              true,
			"managed_ruleset_refs": []any{"cf_managed"},
		},
	}

	cfUID := cloudjoin.CloudResourceUID(acct, "aws-global", "aws_cloudfront_distribution", cfARN)
	cases := []struct {
		name      string
		aliases   []any
		extraRes  []facts.Envelope
		extraRels []facts.Envelope
		webACLID  string
		wantWAF   string
	}{
		{
			name:    "alias order [nol7, protected] merges to protected_l7",
			aliases: []any{"nol7.example.com", "prot.example.com"},
			wantWAF: WAFPostureProtectedL7,
		},
		{
			name:    "alias order [protected, nol7] merges to protected_l7",
			aliases: []any{"prot.example.com", "nol7.example.com"},
			wantWAF: WAFPostureProtectedL7,
		},
		{
			name:     "AWS WAF waf_no_l7_rules does not shadow Cloudflare protected_l7",
			aliases:  []any{"prot.example.com"},
			extraRes: []facts.Envelope{awsWAFNoL7},
			extraRels: []facts.Envelope{
				indirectRelEnvelope("r-cf-waf", acct, "aws-global", "cloudfront_distribution_uses_waf_web_acl", cfARN, cfARN, wafARN, wafARN, "aws_wafv2_web_acl", nil),
			},
			wantWAF: WAFPostureProtectedL7,
		},
		{
			name:     "unresolved AWS web_acl_id (unknown) does not shadow Cloudflare protected_l7",
			aliases:  []any{"prot.example.com"},
			webACLID: "arn:aws:wafv2:us-east-1:111122223333:global/webacl/missing/w9",
			wantWAF:  WAFPostureProtectedL7,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfAttrs := map[string]any{
				"enabled": true,
				"aliases": tc.aliases,
				"origins": []any{map[string]any{
					"id":                  "alb",
					"domain_name":         "merge-alb-1.us-east-1.elb.amazonaws.com",
					"custom_header_names": []any{"X-Origin-Verify"},
				}},
			}
			if tc.webACLID != "" {
				cfAttrs["web_acl_id"] = tc.webACLID
			}
			cf := indirectResourceEnvelope("f-cf", acct, "aws-global", "aws_cloudfront_distribution", cfARN, cfARN, cfAttrs)
			res := append([]facts.Envelope{cf, alb, lis, tg, ec2}, tc.extraRes...)
			rels := append(slices.Clone(baseRels), tc.extraRels...)
			got, err := ExtractIndirectExposureRows(IndirectExposureInput{
				ResourceEnvelopes:     res,
				RelationshipEnvelopes: rels,
				CloudflareEnvelopes:   []facts.Envelope{cfWAFNoL7, cfWAFProtected},
			})
			if err != nil {
				t.Fatalf("ExtractIndirectExposureRows() error = %v", err)
			}
			var cfEdge map[string]any
			for _, edge := range got.EdgeRows {
				if edge["entry_point_uid"] == cfUID {
					cfEdge = edge
					break
				}
			}
			if cfEdge == nil {
				t.Fatalf("missing cloudfront edge in %+v", got.EdgeRows)
			}
			if cfEdge["waf_posture"] != tc.wantWAF {
				t.Fatalf("waf_posture = %v, want %s (edge=%+v)", cfEdge["waf_posture"], tc.wantWAF, cfEdge)
			}
		})
	}
}
