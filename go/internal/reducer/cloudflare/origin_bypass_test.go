// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
)

func TestEvaluateOriginBypassPostureAllCases(t *testing.T) {
	t.Parallel()

	albARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/web/123"
	listener443ARN := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/web/123/443"
	origin := originCandidate{
		UID:              "123456789012:us-east-1:aws_elbv2_load_balancer:" + albARN,
		Provider:         "aws",
		AccountID:        "123456789012",
		Region:           "us-east-1",
		ResourceType:     "aws_elbv2_load_balancer",
		ARN:              albARN,
		ResourceID:       albARN,
		SecurityGroupIDs: []string{"sg-web-1"},
	}

	t.Run("protected by cloudflare CIDRs and SG ref", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "173.245.48.0/20", false),
			awsSGRuleFact("sg-web-1", "ingress", "referenced_security_group", "sg-internal", false),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateProtected || res.Risk || res.Reason != OriginPostureReasonRestrictedCIDRs {
			t.Fatalf("got %+v, want protected / false / %q", res, OriginPostureReasonRestrictedCIDRs)
		}
	})

	t.Run("uninspected prefix_list fails closed to unknown", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "prefix_list", "pl-customer-arbitrary-public-cidrs", false),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonUnresolvedPrefixList {
			t.Fatalf("prefix_list got %+v, want unknown / false / %q", res, OriginPostureReasonUnresolvedPrefixList)
		}
		elb := originCandidate{
			UID:              "123456789012:us-east-1:aws_elb_load_balancer:classic-elb",
			Provider:         "aws",
			AccountID:        "123456789012",
			Region:           "us-east-1",
			ResourceType:     "aws_elb_load_balancer",
			ResourceID:       "classic-elb",
			SecurityGroupIDs: []string{"sg-web-1"},
		}
		elbRes := EvaluateOriginBypassPosture(elb, "elb.example.com", nil, idx)
		if elbRes.State != BypassStateUnknown || elbRes.Risk || elbRes.Reason != OriginPostureReasonUnresolvedPrefixList {
			t.Fatalf("classic ELB prefix_list got %+v, want unknown / false / %q", elbRes, OriginPostureReasonUnresolvedPrefixList)
		}
	})

	t.Run("prefix_list plus 0.0.0.0/0 still evaluates to bypass_risk when no edge header", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "prefix_list", "pl-customer-arbitrary-public-cidrs", false),
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
			awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "forward", "target_group_arn": "tg-1"}}),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateBypassRisk || !res.Risk {
			t.Fatalf("prefix_list + 0.0.0.0/0 got %+v, want bypass_risk / true", res)
		}
	})

	t.Run("unknown when 0.0.0.0/0 allowed and every listener rule enforces concrete edge header name without value proof", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			headerValue string
		}{
			{name: "opaque_secret_unverified", headerValue: "secret-v1"},
			{name: "guessable_literal_one", headerValue: "1"},
			{name: "guessable_literal_cloudflare", headerValue: "cloudflare"},
			{name: "rotated_or_mismatched_unverified", headerValue: "rotated-old-token"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
					awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
					awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "fixed-response"}}),
					awsListenerRuleFact(listener443ARN, "1", false, []map[string]any{{"type": "forward", "target_group_arn": "tg-1"}}, []map[string]any{
						{"field": "host-header", "host_header_values": []string{"api.example.com"}},
						{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{tc.headerValue}},
					}),
				})
				edgeHeaders := map[string]struct{}{"x-origin-verify": {}}
				res := EvaluateOriginBypassPosture(origin, "api.example.com", edgeHeaders, idx)
				if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified {
					t.Fatalf("%s: got %+v, want unknown / false / %q (never protected without Cloudflare header value proof)",
						tc.name, res, OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified)
				}
			})
		}
	})

	t.Run("bypass risk when 0.0.0.0/0 allowed and no edge header on forwarding rule", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv6", "::/0", true),
			awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "forward", "target_group_arn": "tg-default"}}),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateBypassRisk || !res.Risk || res.Reason != OriginPostureReasonInternetSGWithoutEdgeHeader {
			t.Fatalf("got %+v, want bypass_risk / true / %q", res, OriginPostureReasonInternetSGWithoutEdgeHeader)
		}
	})

	t.Run("bypass risk when only a subset of listener rules enforces edge header", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
			awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "fixed-response"}}),
			awsListenerRuleFact(listener443ARN, "1", false, []map[string]any{{"type": "forward", "target_group_arn": "tg-api"}}, []map[string]any{
				{"field": "host-header", "host_header_values": []string{"api.example.com"}},
				{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"secret-v1"}},
			}),
			awsListenerRuleFact(listener443ARN, "2", false, []map[string]any{{"type": "forward", "target_group_arn": "tg-admin"}}, []map[string]any{
				{"field": "host-header", "host_header_values": []string{"admin.example.com"}},
			}),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", map[string]struct{}{"x-origin-verify": {}}, idx)
		if res.State != BypassStateBypassRisk || !res.Risk || res.Reason != OriginPostureReasonInconsistentEdgeHeaderEnforcement {
			t.Fatalf("got %+v, want bypass_risk / true / %q", res, OriginPostureReasonInconsistentEdgeHeaderEnforcement)
		}
	})

	t.Run("bypass risk when rule enforces header but listener default forward bypasses it", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
			awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "forward", "target_group_arn": "tg-fallback"}}),
			awsListenerRuleFact(listener443ARN, "1", false, []map[string]any{{"type": "forward", "target_group_arn": "tg-api"}}, []map[string]any{
				{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"secret-v1"}},
			}),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", map[string]struct{}{"x-origin-verify": {}}, idx)
		if res.State != BypassStateBypassRisk || !res.Risk || res.Reason != OriginPostureReasonInconsistentEdgeHeaderEnforcement {
			t.Fatalf("got %+v, want bypass_risk / true / %q", res, OriginPostureReasonInconsistentEdgeHeaderEnforcement)
		}
	})

	t.Run("conservative unknown when SG evidence is missing", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, nil)
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonSGMissing {
			t.Fatalf("got %+v, want unknown / false / %q", res, OriginPostureReasonSGMissing)
		}
	})

	t.Run("conservative unknown when SG open but listener evidence is missing", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
		})
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonListenerMissing {
			t.Fatalf("got %+v, want unknown / false / %q", res, OriginPostureReasonListenerMissing)
		}
	})

	t.Run("adversarial edge header bypass rejects empty edgeSecretHeaders, mismatches, wildcards, and non-http-header fields", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			edgeHeaders map[string]struct{}
			conditions  []map[string]any
		}{
			{
				name:        "empty edgeSecretHeaders with X-Forwarded-For",
				edgeHeaders: nil,
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "X-Forwarded-For", "http_header_values": []string{"1.2.3.4"}},
				},
			},
			{
				name:        "empty edgeSecretHeaders map even with X-Origin-Verify",
				edgeHeaders: map[string]struct{}{},
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"secret-v1"}},
				},
			},
			{
				name:        "mismatched header User-Agent vs Cloudflare secret",
				edgeHeaders: map[string]struct{}{"x-origin-verify": {}},
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "User-Agent", "http_header_values": []string{"Cloudflare"}},
				},
			},
			{
				name:        "wildcard star header value",
				edgeHeaders: map[string]struct{}{"x-origin-verify": {}},
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"*"}},
				},
			},
			{
				name:        "wildcard star-question header value",
				edgeHeaders: map[string]struct{}{"x-origin-verify": {}},
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"*?"}},
				},
			},
			{
				name:        "wildcard mixed with concrete secret value",
				edgeHeaders: map[string]struct{}{"x-origin-verify": {}},
				conditions: []map[string]any{
					{"field": "http-header", "http_header_name": "X-Origin-Verify", "http_header_values": []string{"secret-v1", "*"}},
				},
			},
			{
				name:        "non-http-header field carrying http_header metadata",
				edgeHeaders: map[string]struct{}{"x-origin-verify": {}},
				conditions: []map[string]any{
					{"field": "host-header", "host_header_values": []string{"api.example.com"}, "http_header_name": "X-Origin-Verify", "http_header_values": []string{"secret-v1"}},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
					awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
					awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "fixed-response"}}),
					awsListenerRuleFact(listener443ARN, "1", false, []map[string]any{{"type": "forward", "target_group_arn": "tg-1"}}, tc.conditions),
				})
				res := EvaluateOriginBypassPosture(origin, "api.example.com", tc.edgeHeaders, idx)
				if res.State != BypassStateBypassRisk || !res.Risk || res.Reason != OriginPostureReasonInternetSGWithoutEdgeHeader {
					t.Fatalf("%s: got %+v, want bypass_risk / true / %q", tc.name, res, OriginPostureReasonInternetSGWithoutEdgeHeader)
				}
			})
		}
	})

	t.Run("supernet CIDRs overlapping private/loopback/link-local/ULA evaluate to bypass_risk", func(t *testing.T) {
		t.Parallel()
		for _, supernet := range []string{
			"10.0.0.0/7",
			"172.16.0.0/11",
			"192.168.0.0/15",
			"127.0.0.0/7",
			"169.254.0.0/15",
			"fc00::/6",
			"fe80::/9",
			"10.0.0.0/1",
			"::1/1",
		} {
			t.Run(supernet, func(t *testing.T) {
				t.Parallel()
				kind := "cidr_ipv4"
				if supernet == "fc00::/6" || supernet == "fe80::/9" || supernet == "::1/1" {
					kind = "cidr_ipv6"
				}
				idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
					awsSGRuleFact("sg-web-1", "ingress", kind, supernet, false),
					awsListenerFact(albARN, listener443ARN, 443, []map[string]any{{"type": "forward", "target_group_arn": "tg-default"}}),
				})
				res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
				if res.State != BypassStateBypassRisk || !res.Risk {
					t.Fatalf("supernet %s got %+v, want bypass_risk / true", supernet, res)
				}
			})
		}
	})

	t.Run("strict private subnets stay protected", func(t *testing.T) {
		t.Parallel()
		for _, cidr := range []string{"10.20.30.0/24", "172.16.5.0/24", "192.168.10.0/24", "fc00::/8", "fe80::/64", "::1/128"} {
			kind := "cidr_ipv4"
			if cidr == "fc00::/8" || cidr == "fe80::/64" || cidr == "::1/128" {
				kind = "cidr_ipv6"
			}
			idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
				awsSGRuleFact("sg-web-1", "ingress", kind, cidr, false),
			})
			res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
			if res.State != BypassStateProtected || res.Risk || res.Reason != OriginPostureReasonRestrictedCIDRs {
				t.Fatalf("private subnet %s got %+v, want protected / false / %q", cidr, res, OriginPostureReasonRestrictedCIDRs)
			}
		}
	})

	t.Run("non-ALB origin returns not applicable reason instead of SG missing", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, nil)
		for _, cand := range []originCandidate{
			{UID: "cf-uid", Provider: "aws", ResourceType: "aws_cloudfront_distribution"},
			{UID: "gcp-uid", Provider: "gcp", ResourceType: "compute.googleapis.com/ForwardingRule"},
		} {
			res := EvaluateOriginBypassPosture(cand, "cdn.example.com", nil, idx)
			if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonNotApplicableToOriginType {
				t.Fatalf("%s got %+v, want unknown / false / %s", cand.ResourceType, res, OriginPostureReasonNotApplicableToOriginType)
			}
		}
	})

	t.Run("classic ELB evaluates SG posture", func(t *testing.T) {
		t.Parallel()
		elb := originCandidate{
			UID:              "123456789012:us-east-1:aws_elb_load_balancer:classic-elb",
			Provider:         "aws",
			AccountID:        "123456789012",
			Region:           "us-east-1",
			ResourceType:     "aws_elb_load_balancer",
			ResourceID:       "classic-elb",
			SecurityGroupIDs: []string{"sg-elb"},
		}
		protIdx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-elb", "ingress", "cidr_ipv4", "173.245.48.0/20", false),
		})
		if res := EvaluateOriginBypassPosture(elb, "elb.example.com", nil, protIdx); res.State != BypassStateProtected || res.Reason != OriginPostureReasonRestrictedCIDRs {
			t.Fatalf("restricted classic ELB got %+v, want protected", res)
		}
		openIdx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-elb", "ingress", "cidr_ipv4", "0.0.0.0/0", true),
		})
		if res := EvaluateOriginBypassPosture(elb, "elb.example.com", nil, openIdx); res.State != BypassStateBypassRisk || !res.Risk {
			t.Fatalf("open classic ELB got %+v, want bypass_risk", res)
		}
	})

	t.Run("truncated origin evidence fails closed to unknown", func(t *testing.T) {
		t.Parallel()
		idx := buildTestOriginIndex(t, []cloudflare.OriginCandidateFact{
			awsSGRuleFact("sg-web-1", "ingress", "cidr_ipv4", "173.245.48.0/20", false),
		})
		idx.truncated = true
		res := EvaluateOriginBypassPosture(origin, "api.example.com", nil, idx)
		if res.State != BypassStateUnknown || res.Risk || res.Reason != OriginPostureReasonOriginEvidenceTruncated {
			t.Fatalf("truncated index got %+v, want unknown / false / %q", res, OriginPostureReasonOriginEvidenceTruncated)
		}
	})
}
