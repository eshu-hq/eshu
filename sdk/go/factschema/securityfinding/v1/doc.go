// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package v1 defines the schema-version-1 typed payload structs for the
// provider-neutral cloud security finding, vulnerability posture, and Trusted
// Advisor fact kinds (Contract System v1 §3.1,
// docs/internal/design/contract-system-v1.md), decoded through the parent
// factschema package's kind-keyed seams (decode_securityfinding.go,
// decode_vulnerability_posture.go, decode_trusted_advisor.go):
//
//   - "cloud_security_finding" (CloudSecurityFinding): normalized cloud
//     security, posture, vulnerability, and health findings from sources such
//     as AWS GuardDuty, AWS Security Hub, AWS Inspector, AWS Config, AWS
//     Health, and future GCP/Azure finding feeds, including additive-optional
//     vulnerability enrichment (CVE, package/version, EPSS, fix/exploit flags,
//     remediation action, archived counts), container image metadata on
//     AffectedResource, actor session identity on ActorSummary
//     (principal_id, role_session_name, user_name), and the is_sample flag
//     for provider-generated synthetic findings (for example GuardDuty
//     CreateSampleFindings).
//   - "cloud_resource_vulnerability_posture" (CloudResourceVulnerabilityPosture):
//     per-resource vulnerability scan coverage status and severity/remediation
//     aggregate counts.
//   - "cloud_trusted_advisor_check" (CloudTrustedAdvisorCheck): check- or
//     recommendation-level Trusted Advisor status and resource counts.
//   - "cloud_trusted_advisor_resource" (CloudTrustedAdvisorResource): flagged
//     or evaluated resource records under a Trusted Advisor check.
//
// Unlike legacy pre-typing migrated kinds that accept present-but-empty
// required strings, all four contracts are strict v1 contracts enforced by
// their Decode* functions: required strings must be present, non-null, and
// non-blank; closed enums must match their allowed sets; numeric scores and
// counts must satisfy their declared bounds; and optional RFC3339 timestamps
// must parse as time.RFC3339Nano.
//
// Privacy and sanitization boundary: ActionSummary, ActorSummary, and
// CloudTrustedAdvisorResource.Metadata carry sanitized metadata only and must
// never declare fields for secret keys, tokens, credentials, or raw request
// payloads. All top-level JSON Schemas remain open (additionalProperties: true)
// so collector boundary keys are permitted and ignored on decode.
package v1
