// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package suppress decodes vulnerability suppression facts and evaluates
// operator, VEX, and provider-dismissal suppression decisions against
// supply-chain impact findings.
//
// BuildVulnerabilitySuppressions validates schema invariants—rejecting missing
// identity anchors, invalid source/justification pairs, and expiry-less
// ignored suppressions as per-fact quarantined records without aborting valid
// siblings. EvaluateSupplyChainSuppression resolves matching scope rules across
// a finding's coalesced advisory-group member set, deployment context, and
// expiration window while preserving advisory-retracted precedence.
package suppress
