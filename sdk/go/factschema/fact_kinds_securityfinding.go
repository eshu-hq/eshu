// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// Security finding, vulnerability posture, and Trusted Advisor fact kinds
// (eshu-hq/eshu-sdk#118, eshu-hq/eshu#12404, eshu-hq/eshu-sdk#123,
// eshu-hq/eshu#12453). Split into their own file because fact_kinds.go is near
// the 500-line file cap.
const (
	// FactKindCloudSecurityFinding is the "cloud_security_finding" fact kind:
	// a provider-neutral normalized cloud security, posture, vulnerability, or
	// health finding.
	FactKindCloudSecurityFinding = "cloud_security_finding"

	// FactKindCloudResourceVulnerabilityPosture is the
	// "cloud_resource_vulnerability_posture" fact kind: per-resource
	// vulnerability scan coverage status and severity/remediation counts.
	FactKindCloudResourceVulnerabilityPosture = "cloud_resource_vulnerability_posture"

	// FactKindCloudTrustedAdvisorCheck is the "cloud_trusted_advisor_check"
	// fact kind: check- or recommendation-level Trusted Advisor status and
	// resource counts.
	FactKindCloudTrustedAdvisorCheck = "cloud_trusted_advisor_check"

	// FactKindCloudTrustedAdvisorResource is the
	// "cloud_trusted_advisor_resource" fact kind: one evaluated or flagged
	// resource under a Trusted Advisor check.
	FactKindCloudTrustedAdvisorResource = "cloud_trusted_advisor_resource"
)
