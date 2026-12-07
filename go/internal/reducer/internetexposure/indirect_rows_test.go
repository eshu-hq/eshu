// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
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
