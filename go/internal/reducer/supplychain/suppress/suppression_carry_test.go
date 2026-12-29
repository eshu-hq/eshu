// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// carrySuppression builds a live operator suppression naming the given
// anchors for the carry/orphan tally tests.
func carrySuppression(id, cveID, advisoryID string, authored time.Time) VulnerabilitySuppression {
	return VulnerabilitySuppression{
		SuppressionID: id,
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: chain.VulnerabilitySuppressionJustificationNotAffected,
		AuthoredAt:    authored,
		Scope:         VulnerabilitySuppressionScope{CVEID: cveID, AdvisoryID: advisoryID},
	}
}

func carryFinding(cveID string, members []string, suppression finding.SupplyChainSuppressionDecision) finding.SupplyChainImpactFinding {
	return finding.SupplyChainImpactFinding{
		CVEID:                cveID,
		AdvisoryID:           cveID,
		AdvisoryGroupMembers: members,
		Suppression:          suppression,
	}
}

func hidingDecision(id string) finding.SupplyChainSuppressionDecision {
	return finding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateNotAffected, SuppressionID: id}
}

// TestCountSuppressionCarryViaMemberAnchor is the #10408 L3 failing
// regression for the carried-coverage sub-signal: a new finding hidden by a
// suppression through a member anchor that is not its canonical key counts
// as carried, while a suppression naming the canonical key does not.
func TestCountSuppressionCarryViaMemberAnchor(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	authored := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	member := carrySuppression("suppression-member", "CVE-2026-0402", "", authored)
	canonical := carrySuppression("suppression-canonical", "CVE-2026-0401", "", authored)
	findings := []finding.SupplyChainImpactFinding{
		carryFinding("CVE-2026-0401", []string{"CVE-2026-0401", "CVE-2026-0402"}, hidingDecision("suppression-member")),
		carryFinding("CVE-2026-0401", []string{"CVE-2026-0401", "CVE-2026-0402"}, hidingDecision("suppression-canonical")),
	}
	got := CountSuppressionCarry([]VulnerabilitySuppression{member, canonical}, findings, []string{"CVE-2026-0401", "CVE-2026-0402"}, nil, now)
	if got.Carried != 1 {
		t.Fatalf("carried = %d, want 1 (only the member-anchor hide counts)", got.Carried)
	}
	if got.Orphaned != 0 {
		t.Fatalf("orphaned = %d, want 0 (both suppressions still cite a fragment)", got.Orphaned)
	}
}

// TestCountSuppressionOrphanedBySplit is the #10408 L3 failing regression
// for the split-orphan sub-signal: a live suppression naming a re-key
// touched id that no new finding cites anymore counts as orphaned, while an
// expired suppression, a suppression still cited through scope mismatch, and
// a suppression naming an untouched id do not.
func TestCountSuppressionOrphanedBySplit(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	authored := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	orphan := carrySuppression("suppression-orphan", "", "GHSA-0402-cccc", authored)
	mismatch := carrySuppression("suppression-mismatch", "", "GHSA-0402-cccc", authored)
	expired := carrySuppression("suppression-expired", "", "GHSA-0402-cccc", authored)
	expired.ExpiresAtPresent = true
	expired.ExpiresAt = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	unrelated := carrySuppression("suppression-unrelated", "", "GHSA-9999-zzzz", authored)
	suppressions := []VulnerabilitySuppression{orphan, mismatch, expired, unrelated}
	findings := []finding.SupplyChainImpactFinding{
		carryFinding("CVE-2026-0300", []string{"CVE-2026-0300", "GHSA-0300-aaaa"}, finding.SupplyChainSuppressionDecision{
			State:         SupplyChainSuppressionStateScopeMismatch,
			SuppressionID: "suppression-mismatch",
		}),
		carryFinding("CVE-2026-0301", []string{"CVE-2026-0301"}, finding.SupplyChainSuppressionDecision{
			State:         SupplyChainSuppressionStateExpired,
			SuppressionID: "suppression-expired",
		}),
	}
	touched := []string{"CVE-2026-0300", "GHSA-0300-aaaa", "GHSA-0402-cccc", "CVE-2026-0301"}
	got := CountSuppressionCarry(suppressions, findings, touched, nil, now)
	if got.Orphaned != 1 {
		t.Fatalf("orphaned = %d, want 1 (only the live uncited suppression naming a touched dead id)", got.Orphaned)
	}
	if got.Carried != 0 {
		t.Fatalf("carried = %d, want 0 (no hiding decision cites a suppression)", got.Carried)
	}
}

// TestCountSuppressionOrphanedNeedsRekey pins the re-key gate: the same
// uncited suppression on a pass that changed no group identity is ordinary
// coverage loss, not a split orphan, and must not count.
func TestCountSuppressionOrphanedNeedsRekey(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	authored := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	suppressions := []VulnerabilitySuppression{carrySuppression("suppression-orphan", "", "GHSA-0402-cccc", authored)}
	findings := []finding.SupplyChainImpactFinding{
		carryFinding("CVE-2026-0300", []string{"CVE-2026-0300"}, finding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateActive}),
	}
	got := CountSuppressionCarry(suppressions, findings, nil, nil, now)
	if got.Orphaned != 0 {
		t.Fatalf("orphaned = %d, want 0 (no group change, no split orphan)", got.Orphaned)
	}
}

// TestCountSuppressionOrphanedViaChangedMember pins the F1 in-play
// extension: a live suppression naming a non-group member id that no
// touched group names still orphans when the re-key unioned that member
// into the changed set, and stays silent when it did not.
func TestCountSuppressionOrphanedViaChangedMember(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	authored := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	suppressions := []VulnerabilitySuppression{carrySuppression("suppression-orphan", "", "GHSA-0402-mmmm", authored)}
	findings := []finding.SupplyChainImpactFinding{
		carryFinding("CVE-2026-0300", []string{"CVE-2026-0300"}, finding.SupplyChainSuppressionDecision{State: SupplyChainSuppressionStateActive}),
	}
	touched := []string{"CVE-2026-0300"}
	changed := []string{"CVE-2026-0300", "GHSA-0402-mmmm"}
	got := CountSuppressionCarry(suppressions, findings, touched, changed, now)
	if got.Orphaned != 1 {
		t.Fatalf("orphaned = %d, want 1 (member id in play via the changed union, cited nowhere)", got.Orphaned)
	}
	quiet := CountSuppressionCarry(suppressions, findings, touched, nil, now)
	if quiet.Orphaned != 0 {
		t.Fatalf("orphaned = %d, want 0 (member id in no in-play set)", quiet.Orphaned)
	}
}
