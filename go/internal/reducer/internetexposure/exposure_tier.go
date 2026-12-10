// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ExposureTier is the closed canonical internet-exposure classification shared
// across EC2 instances, ECR container images, and Lambda functions.
type ExposureTier string

const (
	// ExposureTierPublicDirectReachable marks a workload with a public IP or
	// public endpoint and a permissive internet ingress rule/policy.
	ExposureTierPublicDirectReachable ExposureTier = "PUBLIC-DIRECT+REACHABLE"
	// ExposureTierPublicViaLBReachable marks a workload exposed through an
	// internet-facing ALB/NLB, API Gateway, CloudFront distribution, or public
	// Function URL with confirmed reachable ports.
	ExposureTierPublicViaLBReachable ExposureTier = "PUBLIC-VIA-LB+REACHABLE"
	// ExposureTierPublicViaLB marks a workload attached to an internet-facing
	// LB/CDN/gateway where reachability or port proof is partial or restricted.
	ExposureTierPublicViaLB ExposureTier = "PUBLIC-VIA-LB"
	// ExposureTierPublicIPNotOpen marks a workload with a public IP/endpoint
	// whose observed security-group rules deny 0.0.0.0/0 and ::/0 ingress.
	ExposureTierPublicIPNotOpen ExposureTier = "PUBLIC-IP-NOT-OPEN"
	// ExposureTierPrivate marks an active private-only workload with no direct
	// or indirect internet exposure.
	ExposureTierPrivate ExposureTier = "PRIVATE"
	// ExposureTierUnusedInRuntime marks an ECR container image digest with zero
	// active ECS task, Lambda function, or Kubernetes runtime references.
	ExposureTierUnusedInRuntime ExposureTier = "UNUSED_IN_RUNTIME"
)

const (
	minInternetPort         = 1
	maxInternetPort         = 65535
	maxExpandedSGPortRange  = 64
	defaultHTTPSIngressPort = 443
)

// ExposureAssessment captures a derived exposure tier and its deterministic
// sorted, deduplicated open internet ports.
type ExposureAssessment struct {
	Tier              ExposureTier `json:"exposure_tier"`
	OpenInternetPorts []int        `json:"open_internet_ports"`
	Reason            string       `json:"reason,omitempty"`
	Ambiguous         bool         `json:"ambiguous,omitempty"`
}

// ExposureTierRank returns the deterministic precedence rank for tier (higher
// means more exposed). Unknown or empty tiers return 0.
func ExposureTierRank(tier ExposureTier) int {
	switch tier {
	case ExposureTierPublicDirectReachable:
		return 6
	case ExposureTierPublicViaLBReachable:
		return 5
	case ExposureTierPublicViaLB:
		return 4
	case ExposureTierPublicIPNotOpen:
		return 3
	case ExposureTierPrivate:
		return 2
	case ExposureTierUnusedInRuntime:
		return 1
	default:
		return 0
	}
}

// HigherExposureTier returns the higher-precedence tier between a and b.
func HigherExposureTier(a, b ExposureTier) ExposureTier {
	if ExposureTierRank(b) > ExposureTierRank(a) {
		return b
	}
	return a
}

func isExposedTier(tier ExposureTier) bool {
	return ExposureTierRank(tier) >= ExposureTierRank(ExposureTierPublicViaLB)
}

// NormalizeOpenInternetPorts returns a non-nil, sorted, deduplicated slice of
// valid TCP/UDP internet ports in [1, 65535].
func NormalizeOpenInternetPorts(ports []int) []int {
	if len(ports) == 0 {
		return []int{}
	}
	seen := make(map[int]struct{}, len(ports))
	out := make([]int, 0, len(ports))
	for _, port := range ports {
		if port < minInternetPort || port > maxInternetPort {
			continue
		}
		if _, dup := seen[port]; dup {
			continue
		}
		seen[port] = struct{}{}
		out = append(out, port)
	}
	sort.Ints(out)
	return out
}

func mergeOpenInternetPorts(sets ...[]int) []int {
	var combined []int
	for _, set := range sets {
		combined = append(combined, set...)
	}
	return NormalizeOpenInternetPorts(combined)
}

// EC2ExposureTierInput holds direct and indirect exposure evidence for one EC2
// instance.
type EC2ExposureTierInput struct {
	PublicIPAssociated          *bool
	DirectInternetReachable     bool
	DirectIngressRulesObserved  bool
	DirectOpenInternetPorts     []int
	IndirectExposed             bool
	IndirectReachablePorts      []int
	IndirectReachabilityPartial bool
	// InternalOnlyLB is retained for compatibility and never overrides public or unknown direct posture.
	InternalOnlyLB bool
}

// DeriveEC2ExposureTier derives the standardized ExposureTier and normalized
// open internet ports for an EC2 instance from direct and indirect evidence.
// Missing evidence fails closed (empty tier, Ambiguous=true).
func DeriveEC2ExposureTier(input EC2ExposureTierInput) ExposureAssessment {
	if input.PublicIPAssociated != nil && *input.PublicIPAssociated && input.DirectInternetReachable {
		return ExposureAssessment{
			Tier:              ExposureTierPublicDirectReachable,
			OpenInternetPorts: mergeOpenInternetPorts(input.DirectOpenInternetPorts, input.IndirectReachablePorts),
			Reason:            ec2InternetExposureReasonPublicIPReachableFromInternetSG,
		}
	}
	if input.IndirectExposed {
		ports := NormalizeOpenInternetPorts(input.IndirectReachablePorts)
		if !input.IndirectReachabilityPartial && len(ports) > 0 {
			return ExposureAssessment{
				Tier:              ExposureTierPublicViaLBReachable,
				OpenInternetPorts: ports,
				Reason:            "indirect_exposed_reachable",
			}
		}
		return ExposureAssessment{
			Tier:              ExposureTierPublicViaLB,
			OpenInternetPorts: ports,
			Reason:            "indirect_exposed_partial",
		}
	}
	if input.PublicIPAssociated != nil && *input.PublicIPAssociated && input.DirectIngressRulesObserved {
		return ExposureAssessment{
			Tier:              ExposureTierPublicIPNotOpen,
			OpenInternetPorts: []int{},
			Reason:            ec2InternetExposureReasonNoInternetReachableSG,
		}
	}
	if input.PublicIPAssociated != nil && !*input.PublicIPAssociated {
		return ExposureAssessment{
			Tier:              ExposureTierPrivate,
			OpenInternetPorts: []int{},
			Reason:            ec2InternetExposureReasonNoPublicIP,
		}
	}
	return ExposureAssessment{
		Tier:              "",
		OpenInternetPorts: []int{},
		Reason:            ec2InternetExposureReasonReachabilityUnresolved,
		Ambiguous:         true,
	}
}

// exposureTierValue returns nil when tier is empty so Cypher SET clears
// exposure_tier rather than storing an out-of-enum empty string.
func exposureTierValue(tier ExposureTier) any {
	if tier == "" {
		return nil
	}
	return string(tier)
}

func formatNodeRowExposureTiers(rows []map[string]any) string {
	counts := make(map[string]int)
	for _, row := range rows {
		if tier, _ := row["exposure_tier"].(string); tier != "" {
			counts[tier]++
		}
	}
	return payloadcore.FormatTally(counts)
}

func extractOpenPortsFromSGRule(rule awsv1.SecurityGroupRule) []int {
	if (rule.IsAllPorts != nil && *rule.IsAllPorts) ||
		(rule.IsAllProtocols != nil && *rule.IsAllProtocols) ||
		rule.FromPort == nil || rule.ToPort == nil {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(rule.IPProtocol)) {
	case "tcp", "udp", "6", "17":
	default:
		return nil
	}
	from := int(*rule.FromPort)
	to := int(*rule.ToPort)
	if from < minInternetPort || to < from || to > maxInternetPort {
		return nil
	}
	if to-from >= maxExpandedSGPortRange {
		return nil
	}
	ports := make([]int, 0, to-from+1)
	for p := from; p <= to; p++ {
		ports = append(ports, p)
	}
	return ports
}
