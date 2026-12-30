// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	supplychainmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/model"
)

func TestVulnerabilitySuppressionFactEnvelope(t *testing.T) {
	t.Parallel()

	scope := map[string]any{"package_id": PackageID, "repository_id": RepositoryID}

	withoutExpiry := VulnerabilitySuppressionFactEnvelope(
		"sup-1", "vex", "component_not_present", "sec-team", "2026-01-01T00:00:00Z", "", scope,
	)
	if withoutExpiry.FactKind != chain.VulnerabilitySuppressionFactKind {
		t.Fatalf("FactKind = %q, want %q", withoutExpiry.FactKind, chain.VulnerabilitySuppressionFactKind)
	}
	if _, hasExpiry := withoutExpiry.Payload["expires_at"]; hasExpiry {
		t.Fatalf("empty expiresAt must omit expires_at from payload: %#v", withoutExpiry.Payload)
	}

	withExpiry := VulnerabilitySuppressionFactEnvelope(
		"sup-2", "vex", "vulnerable_code_not_in_execute_path", "sec-team", "2026-01-01T00:00:00Z", "2026-06-01T00:00:00Z", scope,
	)
	if got := withExpiry.Payload["expires_at"]; got != "2026-06-01T00:00:00Z" {
		t.Fatalf("expires_at = %v, want 2026-06-01T00:00:00Z", got)
	}
}

func TestRangeAndOSHostBuilders(t *testing.T) {
	t.Parallel()

	r1 := SemverLine("1.0.0", "1.2.0")
	if r1.Kind != "SEMVER" || len(r1.Events) != 2 || r1.Events[1].Fixed != "1.2.0" {
		t.Fatalf("SemverLine() = %+v", r1)
	}
	r2 := SemverLastAffectedLine("1.0.0", "1.1.9")
	if r2.Kind != "SEMVER" || len(r2.Events) != 2 || r2.Events[1].LastAffected != "1.1.9" {
		t.Fatalf("SemverLastAffectedLine() = %+v", r2)
	}
	pkgs := AffectedPackageWithRanges(r1, r2)
	if len(pkgs) != 1 || pkgs[0].PackageID != PackageID || len(pkgs[0].AffectedRanges) != 2 {
		t.Fatalf("AffectedPackageWithRanges() = %+v", pkgs)
	}

	base := OSVDebianCurlFact()
	if base.ReleaseLine != "" || len(base.AffectedRanges) != 2 {
		t.Fatalf("OSVDebianCurlFact() = %+v", base)
	}
	in := []supplychainmodel.AffectedPackage{base}
	verified := VerifiedForOSHost(in)
	if verified[0].ReleaseLine != "debian:12" {
		t.Fatalf("VerifiedForOSHost() ReleaseLine = %q, want debian:12", verified[0].ReleaseLine)
	}
	if in[0].ReleaseLine != "" {
		t.Fatalf("VerifiedForOSHost() mutated caller slice")
	}
}
