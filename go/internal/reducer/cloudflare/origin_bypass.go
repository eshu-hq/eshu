// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"net/netip"
	"strings"
)

const (
	// BypassStateProtected marks origins strictly protected against direct origin bypass.
	BypassStateProtected = "protected"
	// BypassStateBypassRisk marks matched origins reachable from internet without uniform edge-secret enforcement.
	BypassStateBypassRisk = "bypass_risk"
	// BypassStateUnknown marks matched origins lacking SG or listener evidence without guessing.
	BypassStateUnknown = "unknown"

	// OriginPostureReasonRestrictedCIDRs indicates ingress is strictly restricted to Cloudflare CIDRs or internal SG refs.
	OriginPostureReasonRestrictedCIDRs = "restricted_to_cloudflare_cidrs"
	// OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified indicates every forwarding rule enforces one concrete edge-header name, but header values are not compared against the stored ALB rule condition value.
	OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified = "edge_header_name_enforced_value_unverified"
	// OriginPostureReasonInternetSGWithoutEdgeHeader indicates open internet ingress without an edge-secret header rule.
	OriginPostureReasonInternetSGWithoutEdgeHeader = "internet_sg_without_edge_header"
	// OriginPostureReasonInconsistentEdgeHeaderEnforcement indicates a subset of rules enforces an edge-secret header while another forwarding rule or default forward omits it.
	OriginPostureReasonInconsistentEdgeHeaderEnforcement = "inconsistent_edge_header_enforcement"
	// OriginPostureReasonSGMissing indicates security-group ingress evidence is absent.
	OriginPostureReasonSGMissing = "origin_security_group_evidence_missing"
	// OriginPostureReasonUnresolvedPrefixList indicates an AWS security-group rule references a managed prefix list whose CIDRs are not expanded in the fact payload.
	OriginPostureReasonUnresolvedPrefixList = "origin_security_group_unresolved_prefix_list"
	// OriginPostureReasonListenerMissing indicates ALB listener/rule evidence is absent.
	OriginPostureReasonListenerMissing = "origin_listener_evidence_missing"
	// OriginPostureReasonOriginEvidenceTruncated indicates origin candidate or SG/listener query results were truncated, so bypass posture fails closed to unknown.
	OriginPostureReasonOriginEvidenceTruncated = "origin_evidence_truncated"
	// OriginPostureReasonNotApplicableToOriginType indicates the matched origin type does not expose AWS ALB/ELB SG/listener evidence for bypass inspection.
	OriginPostureReasonNotApplicableToOriginType = "origin_bypass_check_not_applicable_to_origin_type"
)

// OriginBypassAssessment holds the origin-bypass posture decision for one matched origin.
type OriginBypassAssessment struct {
	State  string
	Risk   bool
	Reason string
}

var cloudflareIPv4CIDRs = []string{
	"173.245.48.0/20",
	"103.21.244.0/22",
	"103.22.200.0/22",
	"103.31.4.0/22",
	"141.101.64.0/18",
	"108.162.192.0/18",
	"190.93.240.0/20",
	"188.114.96.0/20",
	"197.234.240.0/22",
	"198.41.128.0/17",
	"162.158.0.0/15",
	"104.16.0.0/13",
	"104.24.0.0/14",
	"172.64.0.0/13",
	"131.0.72.0/22",
}

var cloudflareIPv6CIDRs = []string{
	"2400:cb00::/32",
	"2606:4700::/32",
	"2803:f800::/32",
	"2405:b500::/32",
	"2405:8100::/32",
	"2a06:98c0::/29",
	"2c0f:f248::/32",
}

var privateOrLocalCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"fc00::/7",
	"::1/128",
	"fe80::/10",
}

var (
	privateOrLocalPrefixes = parsePrefixes(privateOrLocalCIDRs)
	cloudflarePrefixes     = parsePrefixes(append(append([]string(nil), cloudflareIPv4CIDRs...), cloudflareIPv6CIDRs...))
)

func parsePrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		out = append(out, netip.MustParsePrefix(raw))
	}
	return out
}

// EvaluateOriginBypassPosture evaluates direct-to-origin bypass posture for a
// matched cross-cloud origin against AWS security groups, ALB listener rules,
// and optional Cloudflare late-transform edge-secret headers.
func EvaluateOriginBypassPosture(
	origin originCandidate,
	_ string,
	edgeSecretHeaders map[string]struct{},
	idx *originIndex,
) OriginBypassAssessment {
	if idx == nil {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonSGMissing}
	}
	if idx.candidatesTruncated || idx.securityEvidenceTruncated || idx.truncated {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonOriginEvidenceTruncated}
	}
	switch origin.ResourceType {
	case "aws_elbv2_load_balancer":
		return evaluateALBBypassPosture(origin, edgeSecretHeaders, idx)
	case "aws_elb_load_balancer":
		sgState := evaluateSGPosture(origin.SecurityGroupIDs, idx)
		if sgState == sgPostureMissing {
			return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonSGMissing}
		}
		if sgState == sgPostureUnresolvedPrefixList {
			return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonUnresolvedPrefixList}
		}
		if sgState == sgPostureRestricted {
			return OriginBypassAssessment{State: BypassStateProtected, Reason: OriginPostureReasonRestrictedCIDRs}
		}
		return OriginBypassAssessment{
			State:  BypassStateBypassRisk,
			Risk:   true,
			Reason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		}
	default:
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonNotApplicableToOriginType}
	}
}

type sgPosture int

const (
	sgPostureMissing sgPosture = iota
	sgPostureUnresolvedPrefixList
	sgPostureRestricted
	sgPostureInternetOrUnrestricted
)

func evaluateALBBypassPosture(
	origin originCandidate,
	edgeSecretHeaders map[string]struct{},
	idx *originIndex,
) OriginBypassAssessment {
	sgState := evaluateSGPosture(origin.SecurityGroupIDs, idx)
	if sgState == sgPostureMissing {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonSGMissing}
	}
	if sgState == sgPostureUnresolvedPrefixList {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonUnresolvedPrefixList}
	}
	if sgState == sgPostureRestricted {
		return OriginBypassAssessment{State: BypassStateProtected, Reason: OriginPostureReasonRestrictedCIDRs}
	}

	listeners := idx.listenersByALB[origin.ARN]
	if len(listeners) == 0 && origin.ResourceID != "" && origin.ResourceID != origin.ARN {
		listeners = idx.listenersByALB[origin.ResourceID]
	}
	if len(listeners) == 0 {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonListenerMissing}
	}

	var (
		forwardingRules          int
		enforcedForwardingRules  int
		unguardedDefaultForwards int
		observedHeaderNames      = make(map[string]struct{})
	)
	for _, listener := range listeners {
		rules := idx.rulesByListener[listener.ARN]
		hasDefaultRuleFact := false
		for _, r := range rules {
			if r.IsDefault {
				hasDefaultRuleFact = true
			}
			if !hasForwardAction(r.Actions) {
				continue
			}
			forwardingRules++
			if r.IsDefault {
				if hdr, ok := matchingEdgeSecretHeader(r.Conditions, edgeSecretHeaders); ok {
					enforcedForwardingRules++
					observedHeaderNames[hdr] = struct{}{}
				} else {
					unguardedDefaultForwards++
				}
				continue
			}
			if hdr, ok := matchingEdgeSecretHeader(r.Conditions, edgeSecretHeaders); ok {
				enforcedForwardingRules++
				observedHeaderNames[hdr] = struct{}{}
			}
		}
		if !hasDefaultRuleFact && hasForwardAction(listener.DefaultActions) {
			forwardingRules++
			unguardedDefaultForwards++
		}
	}

	if forwardingRules == 0 {
		return OriginBypassAssessment{State: BypassStateUnknown, Reason: OriginPostureReasonListenerMissing}
	}
	if enforcedForwardingRules == 0 {
		return OriginBypassAssessment{
			State:  BypassStateBypassRisk,
			Risk:   true,
			Reason: OriginPostureReasonInternetSGWithoutEdgeHeader,
		}
	}
	if unguardedDefaultForwards > 0 || enforcedForwardingRules < forwardingRules || len(observedHeaderNames) > 1 {
		return OriginBypassAssessment{
			State:  BypassStateBypassRisk,
			Risk:   true,
			Reason: OriginPostureReasonInconsistentEdgeHeaderEnforcement,
		}
	}
	return OriginBypassAssessment{
		State:  BypassStateUnknown,
		Risk:   false,
		Reason: OriginPostureReasonEdgeHeaderNameEnforcedValueUnverified,
	}
}

func evaluateSGPosture(sgIDs []string, idx *originIndex) sgPosture {
	if len(sgIDs) == 0 || idx == nil {
		return sgPostureMissing
	}
	sawAnyRule := false
	allRestricted := true
	sawPrefixList := false
	for _, sgID := range sgIDs {
		rules := idx.sgIngressByID[sgID]
		if len(rules) == 0 {
			allRestricted = false
			continue
		}
		sawAnyRule = true
		for _, rule := range rules {
			if rule.IsInternet != nil && *rule.IsInternet {
				return sgPostureInternetOrUnrestricted
			}
			if rule.SourceValue == "0.0.0.0/0" || rule.SourceValue == "::/0" {
				return sgPostureInternetOrUnrestricted
			}
			switch rule.SourceKind {
			case "referenced_security_group":
				// Safe internal VPC SG-to-SG restriction.
			case "prefix_list":
				// Managed prefix-list CIDR contents are unexpanded in the fact payload; fail closed unless an internet rule overrides.
				sawPrefixList = true
			case "cidr_ipv4", "cidr_ipv6":
				if !isCloudflareOrPrivateCIDR(rule.SourceValue) {
					return sgPostureInternetOrUnrestricted
				}
			default:
				return sgPostureInternetOrUnrestricted
			}
		}
	}
	if !sawAnyRule || !allRestricted {
		return sgPostureMissing
	}
	if sawPrefixList {
		return sgPostureUnresolvedPrefixList
	}
	return sgPostureRestricted
}

func isCloudflareOrPrivateCIDR(raw string) bool {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil || !prefix.IsValid() {
		return false
	}
	masked := prefix.Masked()
	if masked.Bits() <= 0 {
		return false
	}
	return prefixContainedInAny(masked, privateOrLocalPrefixes) ||
		prefixContainedInAny(masked, cloudflarePrefixes)
}

func prefixContainedInAny(masked netip.Prefix, allowed []netip.Prefix) bool {
	for _, allow := range allowed {
		if masked.Addr().Is4() == allow.Addr().Is4() &&
			allow.Contains(masked.Addr()) &&
			masked.Bits() >= allow.Bits() {
			return true
		}
	}
	return false
}

func hasForwardAction(actions []albAction) bool {
	for _, act := range actions {
		if act.Type == "forward" {
			return true
		}
	}
	return false
}

func matchingEdgeSecretHeader(conditions []albCondition, edgeSecretHeaders map[string]struct{}) (string, bool) {
	if len(edgeSecretHeaders) == 0 {
		return "", false
	}
	for _, c := range conditions {
		if strings.ToLower(strings.TrimSpace(c.Field)) != "http-header" {
			continue
		}
		hdrName := strings.ToLower(strings.TrimSpace(c.HTTPHeaderName))
		if hdrName == "" {
			continue
		}
		if _, ok := edgeSecretHeaders[hdrName]; !ok {
			continue
		}
		if !allConcreteEdgeSecretValues(c.HTTPHeaderValues) {
			continue
		}
		return hdrName, true
	}
	return "", false
}

func allConcreteEdgeSecretValues(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for _, v := range values {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || strings.ContainsAny(trimmed, "*?") {
			return false
		}
	}
	return true
}
