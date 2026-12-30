// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// TestOSVUbuntuJoinIgnoresWhichEntryPurlTheMergeKeeps pins ruling C.1 for
// #9848. The converter merges a package's release entries into one fact and
// keeps one entry's purl. Before #9848 an Ubuntu fact joined an installed row
// only when that kept purl carried an @version, so the answer depended on
// OSV's per-entry purl choice and on entry order.
//
// The mixed record is the live UBUNTU-CVE-2016-5419 with the version removed
// from its trusty entry's purl, the versionless shape OSV also publishes for
// Ubuntu. The merge sorts entries by purl and '?' sorts before '@', so the
// mixed fact keeps the versionless purl beside a versioned sibling, and the
// unmodified record keeps a versioned one; the precondition pins both. Each
// record is fed in both entry orders, and every shape and order must give the
// same answer.
func TestOSVUbuntuJoinIgnoresWhichEntryPurlTheMergeKeeps(t *testing.T) {
	t.Parallel()

	const (
		trustyVersioned   = "pkg:deb/ubuntu/curl@7.35.0-1ubuntu2.8?arch=source&distro=trusty"
		trustyVersionless = "pkg:deb/ubuntu/curl?arch=source&distro=trusty"
	)
	// The frozen fixture still carries the versioned Ubuntu shape the ruling
	// reasons about; the versionless "mixed" shape is frozen beside it.
	if got := testutil.OSVFixtureFirstEntryPURL(t, "file-ubuntu-cve-2016-5419"); got != trustyVersioned {
		t.Fatalf("fixture drift: kept purl = %q, want %q", got, trustyVersioned)
	}

	shapes := []struct {
		key           string
		reverse       bool
		wantVersioned bool
	}{
		{key: "built-merge-mixed", reverse: false, wantVersioned: false},
		{key: "built-merge-mixed", reverse: true, wantVersioned: false},
		{key: "built-merge-versioned", reverse: false, wantVersioned: true},
		{key: "built-merge-versioned", reverse: true, wantVersioned: true},
	}
	// Live tags (#9806 PR-2b-1 activation): every range names its release
	// line and each host below is listed (trusty Ubuntu:14.04:LTS, xenial
	// Ubuntu:16.04:LTS), so only the host line's ranges and fixes decide and
	// the precise verdicts are allowed. Exact/known-fixed with a host-tag
	// match is the ruled outcome, not a bug. Merge-order INVARIANCE is the
	// invariant: all four shapes share this table, so both entry orders must
	// agree on the values below, whatever they are.
	rows := []struct {
		name       string
		installed  testutil.InstalledOSRow
		wantStatus finding.SupplyChainImpactStatus
		wantReason string
	}{
		// Host line listed, its range contains the version, no fix at or
		// below it: affected_exact via the release-aware exact path.
		{"trusty below its fix", testutil.UbuntuCurl("14.04", "7.35.0-1ubuntu2.7"), finding.SupplyChainImpactAffectedExact, finding.SupplyChainVersionReasonDPKGAffectedRange},
		// Host line listed, observed equals the host line's own fix:
		// known-fixed via the single-fix shortcut (equal, not above, hence
		// the exact known-fixed reason).
		{"trusty at its fix", testutil.UbuntuCurl("14.04", "7.35.0-1ubuntu2.8"), finding.SupplyChainImpactNotAffectedKnownFixed, finding.SupplyChainVersionReasonDPKGExactKnownFixed},
		{"xenial at its fix", testutil.UbuntuCurl("16.04", "7.47.0-1ubuntu2.1"), finding.SupplyChainImpactNotAffectedKnownFixed, finding.SupplyChainVersionReasonDPKGExactKnownFixed},
	}
	for _, shape := range shapes {
		for _, row := range rows {
			t.Run(shape.key+"/"+row.name, func(t *testing.T) {
				t.Parallel()

				advisory := testutil.ConvertedOSVFixture(t, shape.key, shape.reverse)
				if got := keptAffectedPackagePURLHasVersion(t, advisory); got != shape.wantVersioned {
					t.Fatalf("precondition: kept affected purl versioned = %v, want %v", got, shape.wantVersioned)
				}
				findings := scevaluate.BuildSupplyChainImpactFindings(append(advisory, row.installed.Envelope()))
				if len(findings) != 1 {
					t.Fatalf("findings = %d, want 1 OS package finding", len(findings))
				}
				findingtest.AssertSupplyChainImpactStatus(t, findings[0], row.wantStatus)
				if findings[0].MatchReason != row.wantReason {
					t.Fatalf("MatchReason = %q, want %q", findings[0].MatchReason, row.wantReason)
				}
			})
		}
	}
}

// keptAffectedPackagePURLHasVersion reports whether the one affected-package
// fact the converter emitted kept a purl with an @version.
func keptAffectedPackagePURLHasVersion(t *testing.T, envelopes []facts.Envelope) bool {
	t.Helper()
	var purls []string
	for _, envelope := range envelopes {
		if envelope.FactKind != "vulnerability.affected_package" {
			continue
		}
		purl, _ := envelope.Payload["purl"].(string)
		purls = append(purls, purl)
	}
	if len(purls) != 1 {
		t.Fatalf("affected package facts = %d (%v), want 1 merged fact", len(purls), purls)
	}
	return strings.Contains(purls[0], "@")
}
