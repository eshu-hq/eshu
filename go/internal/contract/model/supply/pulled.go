// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import "time"

// SupplyChainSuppressionState names the reducer decision for one finding
// after VEX, operator-policy, and provider-dismissal suppression facts have
// been evaluated against the finding's identity and evidence path.
type SupplyChainSuppressionState string

// SupplyChainSuppressionDecision is the reducer's per-finding suppression
// outcome. It is always populated (state=active when no suppression matched)
// so the writer can persist a deterministic block and the API can explain
// suppression context regardless of whether the finding is hidden.
type SupplyChainSuppressionDecision struct {
	State          SupplyChainSuppressionState
	SuppressionID  string
	Source         string
	Justification  string
	Author         string
	AuthoredAt     time.Time
	ExpiresAt      time.Time
	Reason         string
	EvidenceRef    string
	VEXDocumentID  string
	VEXStatementID string
	// MatchedID is the finding-side identity the winning suppression named
	// (#10409 D1): a group member id, or the finding's cve_id/advisory_id on
	// a direct naming. MatchedField is the scope field that supplied it
	// ("cve_id" or "advisory_id") and MatchedVia tells a direct naming from
	// a group-member (alias) match. All three are empty when no identity
	// field named the finding, so an operator can audit why a GHSA-named
	// VEX hid a CVE-keyed finding.
	MatchedID    string
	MatchedField string
	MatchedVia   string
}

// PayloadKeyFanOutRemaining is the work-item payload key holding the sorted
// holder scope ids a claim did not reach.
const PayloadKeyFanOutRemaining = "fanout_remaining"

// AdvisoryAuthorityDependency identifies the server-owned grant that made an
// advisory generation available to one scan target. Readers must recheck it
// before selecting or returning a persisted finding.
type AdvisoryAuthorityDependency struct {
	Kind                 string
	ScanTargetID         string
	ID                   string
	RevisionID           string
	AuthorityEpoch       int64
	AdvisoryScopeEpoch   int64
	AdvisoryScopeID      string
	AdvisoryGenerationID string
	ConfigFingerprint    string
	ProviderID           string
	TrustedSourceClass   string
	ContentProfile       string
}
