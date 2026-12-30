// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package findingtest

import (
	"fmt"
	"strings"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// AssertRetractedOffersNoFix is the ruling's invariant: a retracted finding offers no fix.
func AssertRetractedOffersNoFix(t *testing.T, findings []scfinding.SupplyChainImpactFinding) {
	t.Helper()
	for _, finding := range findings {
		if finding.AdvisoryRetraction != nil && (finding.FixedVersion != "" || len(finding.FixedVersionBranches) != 0) {
			t.Errorf("retracted finding %s offers fix %q and branches %#v", finding.AdvisoryID, finding.FixedVersion, finding.FixedVersionBranches)
		}
	}
}

// AssertSupplyChainImpactStatus fails the test unless finding carries the given impact status.
func AssertSupplyChainImpactStatus(
	t *testing.T,
	finding scfinding.SupplyChainImpactFinding,
	status scfinding.SupplyChainImpactStatus,
) {
	t.Helper()
	if finding.Status != status {
		t.Fatalf("Status = %q, want %q for %#v", finding.Status, status, finding)
	}
}

// AssertSupplyChainReachability fails the test unless finding's reachability envelope matches the given state, source, and evidence.
func AssertSupplyChainReachability(
	t *testing.T,
	finding scfinding.SupplyChainImpactFinding,
	state scfinding.SupplyChainReachabilityState,
	source string,
	evidence string,
) {
	t.Helper()

	if finding.Reachability == nil {
		t.Fatal("Reachability = nil, want envelope")
	}
	if finding.Reachability.State != state {
		t.Fatalf("Reachability.State = %q, want %q", finding.Reachability.State, state)
	}
	if finding.Reachability.Source != source {
		t.Fatalf("Reachability.Source = %q, want %q", finding.Reachability.Source, source)
	}
	if finding.Reachability.Evidence != evidence {
		t.Fatalf("Reachability.Evidence = %q, want %q", finding.Reachability.Evidence, evidence)
	}
}

// AssertVendorLineVerdict fails with the verdict, not the whole finding.
func AssertVendorLineVerdict(t *testing.T, got scfinding.SupplyChainImpactFinding, status scfinding.SupplyChainImpactStatus, reason string) {
	t.Helper()
	if got.Status != status || got.MatchReason != reason {
		t.Fatalf("verdict = %s/%s, want %s/%s", got.Status, got.MatchReason, status, reason)
	}
}

// ContainsRemediationMissingEvidence reports whether the remediation's missing-evidence list names want (trimmed).
func ContainsRemediationMissingEvidence(r scfinding.SupplyChainImpactRemediation, want string) bool {
	want = strings.TrimSpace(want)
	for _, value := range r.MissingEvidence {
		if strings.TrimSpace(value) == want {
			return true
		}
	}
	return false
}

// FindingHasAdvisorySource reports whether finding's advisory sources include the given source, advisory id, and modified-at stamp.
func FindingHasAdvisorySource(finding scfinding.SupplyChainImpactFinding, source string, advisoryID string, modifiedAt string) bool {
	for _, advisory := range finding.AdvisorySources {
		if advisory.Source != source {
			continue
		}
		if advisoryID != "" && advisory.AdvisoryID != advisoryID {
			continue
		}
		if modifiedAt != "" && advisory.SourceUpdatedAt != modifiedAt {
			continue
		}
		return true
	}
	return false
}

// FindingHasAlternateSeverity reports whether finding carries an alternate severity from source with the given score.
func FindingHasAlternateSeverity(finding scfinding.SupplyChainImpactFinding, source string, score float64) bool {
	for _, alt := range finding.AlternateSeverities {
		if alt.Source == source && alt.Score == score {
			return true
		}
	}
	return false
}

// FindingHasFixedVersionBranch reports whether finding's fixed-version branches include version from source.
func FindingHasFixedVersionBranch(finding scfinding.SupplyChainImpactFinding, version string, source string) bool {
	for _, branch := range finding.FixedVersionBranches {
		if branch.Version == version && branch.Source == source {
			return true
		}
	}
	return false
}

// OneRecordFinding requires exactly one finding.
func OneRecordFinding(t *testing.T, findings []scfinding.SupplyChainImpactFinding) scfinding.SupplyChainImpactFinding {
	t.Helper()
	if len(findings) != 1 {
		t.Fatalf("findings = %d, want 1: %#v", len(findings), findings)
	}
	return findings[0]
}

// RemediationBranchVersions returns the set of trimmed branch versions across the given fixed-version branches.
func RemediationBranchVersions(branches []scfinding.FixedVersionBranch) map[string]bool {
	out := make(map[string]bool, len(branches))
	for _, branch := range branches {
		out[strings.TrimSpace(branch.Version)] = true
	}
	return out
}

// RepDirectSummary names what a failure message needs from a set of findings.
func RepDirectSummary(findings []scfinding.SupplyChainImpactFinding) string {
	var parts []string
	for _, f := range findings {
		parts = append(parts, fmt.Sprintf("%s/%s adv=%s fix=%q evidence=%v", f.Status, f.MatchReason, f.AdvisoryID, f.FixedVersion, f.EvidenceFactIDs))
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

// SupplyChainImpactFindingForDigest returns the finding whose subject digest matches, failing the test when none does.
func SupplyChainImpactFindingForDigest(t *testing.T, findings []scfinding.SupplyChainImpactFinding, digest string) scfinding.SupplyChainImpactFinding {
	t.Helper()
	for _, finding := range findings {
		if finding.SubjectDigest == digest {
			return finding
		}
	}
	t.Fatalf("no finding for digest %q in %#v", digest, findings)
	return scfinding.SupplyChainImpactFinding{}
}

// SupplyChainImpactFindingsByCVE indexes findings by CVE id; a later finding overwrites an earlier one for the same CVE.
func SupplyChainImpactFindingsByCVE(findings []scfinding.SupplyChainImpactFinding) map[string]scfinding.SupplyChainImpactFinding {
	out := make(map[string]scfinding.SupplyChainImpactFinding, len(findings))
	for _, finding := range findings {
		out[finding.CVEID] = finding
	}
	return out
}

// WantReachability fails the test unless got's reachability matches the given state for the named runtime.
func WantReachability(t *testing.T, got scfinding.SupplyChainImpactFinding, state scfinding.SupplyChainReachabilityState, runtime string) {
	t.Helper()
	if got.Reachability == nil {
		t.Fatalf("%s: Reachability is nil", got.CVEID)
	}
	if got.Reachability.State != state || got.RuntimeReachability != runtime {
		t.Fatalf("%s: state=%q runtime=%q, want state=%q runtime=%q (reason %q)",
			got.CVEID, got.Reachability.State, got.RuntimeReachability, state, runtime, got.Reachability.Reason)
	}
}
