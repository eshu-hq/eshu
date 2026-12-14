// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package portability

import (
	"fmt"
	"slices"
	"strings"
)

// Target is a replatforming destination the classifier maps resources onto.
type Target string

// Supported replatforming targets.
const (
	TargetGCP        Target = "gcp"
	TargetAzure      Target = "azure"
	TargetKubernetes Target = "kubernetes"
)

// Targets returns every supported target in a fixed order.
func Targets() []Target {
	return []Target{TargetGCP, TargetAzure, TargetKubernetes}
}

// ParseTarget normalizes a caller-supplied target. An empty value means
// TargetGCP; any other value outside Targets is an error.
func ParseTarget(raw string) (Target, error) {
	normalized := Target(strings.ToLower(strings.TrimSpace(raw)))
	if normalized == "" {
		return TargetGCP, nil
	}
	if slices.Contains(Targets(), normalized) {
		return normalized, nil
	}
	return "", fmt.Errorf("target_cloud must be one of gcp, azure, kubernetes; got %q", raw)
}

// Tier is how directly a resource maps onto the target platform.
type Tier string

// Portability tiers, from cheapest to most expensive to move.
const (
	// TierPortable resources have a near drop-in target equivalent.
	TierPortable Tier = "portable"
	// TierManagedEquivalent resources have a managed target service with a
	// different API or configuration model.
	TierManagedEquivalent Tier = "managed_equivalent"
	// TierDeepCoupling resources depend on provider-specific semantics that
	// require redesign, not translation.
	TierDeepCoupling Tier = "deep_coupling"
)

// Effort is the coarse migration effort estimate.
type Effort string

// Migration effort levels.
const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
)

// Classification is the portability verdict for one resource type and target.
type Classification struct {
	PortabilityTier  Tier   `json:"portability_tier"`
	TargetEquivalent string `json:"target_equivalent"`
	MigrationEffort  Effort `json:"migration_effort"`
	MigrationNotes   string `json:"migration_notes"`
}

// mapping is one rule's verdict for a single target.
type mapping struct {
	tier       Tier
	equivalent string
	effort     Effort
}

// rule carries the per-target verdicts and shared notes for a resource type
// or resource-type family.
type rule struct {
	gcp   mapping
	azure mapping
	k8s   mapping
	notes string
}

// forTarget returns the rule's mapping for target, defaulting to GCP.
func (r rule) forTarget(target Target) mapping {
	switch target {
	case TargetAzure:
		return r.azure
	case TargetKubernetes:
		return r.k8s
	default:
		return r.gcp
	}
}

// prefixRule applies a rule to every resource type sharing a prefix.
type prefixRule struct {
	prefix string
	rule   rule
}

// m builds a mapping; it keeps the rule tables readable.
func m(tier Tier, equivalent string, effort Effort) mapping {
	return mapping{tier: tier, equivalent: equivalent, effort: effort}
}

// fallbackRule is the deterministic verdict for an unrecognized type.
var fallbackRule = rule{
	gcp:   m(TierManagedEquivalent, "review for a GCP managed equivalent", EffortMedium),
	azure: m(TierManagedEquivalent, "review for an Azure managed equivalent", EffortMedium),
	k8s:   m(TierManagedEquivalent, "review for a Kubernetes-native or operator equivalent", EffortMedium),
	notes: "resource type is not in the portability catalog; treat as a managed-equivalent migration until reviewed",
}

// Classify returns the portability verdict for resourceType on target. Exact
// type rules win over family prefixes (longest prefix first); unknown types
// and targets fall back to managed_equivalent with medium effort. GCP-native
// types are portable to GCP as-is.
func Classify(resourceType string, target Target) Classification {
	normalized := normalizeType(resourceType)
	r, ok := exactRules[normalized]
	if !ok {
		r, ok = prefixRuleFor(normalized)
	}
	if !ok && isGCPNative(normalized) {
		r = gcpNativeRule(normalized)
		ok = true
	}
	if !ok {
		r = fallbackRule
	}
	chosen := r.forTarget(target)
	return Classification{
		PortabilityTier:  chosen.tier,
		TargetEquivalent: chosen.equivalent,
		MigrationEffort:  chosen.effort,
		MigrationNotes:   r.notes,
	}
}

// prefixRuleFor finds the longest matching family prefix.
func prefixRuleFor(normalized string) (rule, bool) {
	for _, p := range prefixRules {
		if strings.HasPrefix(normalized, p.prefix) {
			return p.rule, true
		}
	}
	return rule{}, false
}

// isGCPNative reports whether a type already names a GCP resource.
func isGCPNative(normalized string) bool {
	return strings.HasPrefix(normalized, "google_") ||
		strings.HasPrefix(normalized, "gcp_") ||
		strings.Contains(normalized, ".googleapis.com/")
}

// gcpNativeRule keeps GCP resources in place for a GCP target and maps them
// as managed equivalents elsewhere.
func gcpNativeRule(normalized string) rule {
	return rule{
		gcp:   m(TierPortable, "already on GCP ("+normalized+")", EffortLow),
		azure: m(TierManagedEquivalent, "review for an Azure managed equivalent", EffortMedium),
		k8s:   m(TierManagedEquivalent, "review for a Kubernetes-native or operator equivalent", EffortMedium),
		notes: "GCP-native resource; no move needed for a GCP target",
	}
}

// IsEphemeral reports whether resourceType is an auto-attached or runtime
// artifact (network interfaces, running tasks, log groups, images, rules
// owned by a parent) that IaC normally does not declare directly. Operators
// use it to separate actionable rogue infrastructure from runtime noise.
func IsEphemeral(resourceType string) bool {
	_, ok := ephemeralTypes[normalizeType(resourceType)]
	return ok
}

// EphemeralTypes returns a sorted copy of the ephemeral resource types, for
// binding as a graph query parameter.
func EphemeralTypes() []string {
	out := make([]string, 0, len(ephemeralTypes))
	for rt := range ephemeralTypes {
		out = append(out, rt)
	}
	slices.Sort(out)
	return out
}

func normalizeType(resourceType string) string {
	return strings.ToLower(strings.TrimSpace(resourceType))
}

// ephemeralTypes lists runtime or parent-owned sub-resources.
var ephemeralTypes = map[string]struct{}{
	"aws_cloudwatch_log_group":        {},
	"aws_cloudwatch_logs_log_group":   {},
	"aws_cloudwatch_log_stream":       {},
	"aws_cloudwatch_metric":           {},
	"aws_ec2_network_interface":       {},
	"aws_network_interface":           {},
	"aws_ec2_security_group_rule":     {},
	"aws_security_group_rule":         {},
	"aws_ec2_volume":                  {},
	"aws_ebs_volume":                  {},
	"aws_ec2_snapshot":                {},
	"aws_ebs_snapshot":                {},
	"aws_ecs_task":                    {},
	"aws_ecr_image":                   {},
	"aws_ecr_lifecycle_policy":        {},
	"aws_elasticache_snapshot":        {},
	"aws_elbv2_rule":                  {},
	"aws_lb_listener_rule":            {},
	"aws_iam_access_analyzer_finding": {},
	"aws_kms_grant":                   {},
	"aws_rds_db_snapshot":             {},
	"aws_db_snapshot":                 {},
}
