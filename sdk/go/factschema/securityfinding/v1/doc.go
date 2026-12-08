// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package v1 defines the schema-version-1 typed payload structs for the
// "cloud_security_finding" fact kind (Contract System v1 §3.1,
// docs/internal/design/contract-system-v1.md), decoded through the parent
// factschema package's kind-keyed seam (decode.go, decode_securityfinding.go).
//
// CloudSecurityFinding is a provider-neutral contract covering normalized
// cloud security, posture, vulnerability, and health findings from sources
// such as AWS GuardDuty, AWS Security Hub, AWS Inspector, AWS Config, AWS
// Health, and future GCP/Azure finding feeds. DedupKey holds the canonical
// cross-service deduplication key (for example a GuardDuty finding ARN shared
// between direct GuardDuty collection and Security Hub ASFF so both feeds
// merge cleanly).
package v1
