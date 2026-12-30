// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"testing"
	"time"
)

func TestConsumptionFactBuilders(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "PackageConsumptionFactWithRange",
		PackageConsumptionFactWithRange("con-1", PackageID, RepositoryID, "^1.2.3"), "con-1")
	mustEnvelope(t, "PackageConsumptionFactWithChain",
		PackageConsumptionFactWithChain("con-2", PackageID, RepositoryID, "^1.2.3",
			[]string{"example"}, 1, true), "con-2")
	nuget := NuGetLockfileConsumptionFactWithChain("con-3", "nuget://example", RepositoryID, "[1.2.3]",
		[]string{"Example"}, 1, true)
	mustEnvelope(t, "NuGetLockfileConsumptionFactWithChain", nuget, "con-3")
	if lock, _ := nuget.Payload["lockfile"].(bool); !lock {
		t.Fatalf("NuGetLockfileConsumptionFactWithChain lockfile = %v, want true", nuget.Payload["lockfile"])
	}
	mustEnvelope(t, "MavenConsumptionFact",
		MavenConsumptionFact("con-4", "pkg:maven/example", RepositoryID, "1.2.3"), "con-4")
	mustEnvelope(t, "PackageConsumptionCorrelationEnvelope",
		PackageConsumptionCorrelationEnvelope("corr-1", RepositoryID, PackageID, "package.json"), "corr-1")
	mustEnvelope(t, "VulnerabilityAffectedPackageRangeFact",
		VulnerabilityAffectedPackageRangeFact("aff-1", "CVE-2026-0001", PackageID, "npm", "example", "1.3.0"), "aff-1")
	dep := DepRow("dep-1", "package.json", "example", "1.2.3")
	mustEnvelope(t, "DepRow", dep, "dep-1")
	meta, _ := dep.Payload["entity_metadata"].(map[string]any)
	if lock, _ := meta["lockfile"].(bool); !lock {
		t.Fatalf("DepRow entity_metadata.lockfile = %v, want true", meta["lockfile"])
	}

	observed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	manifest := PackageManifestDependencyFactWithMetadata(
		RepositoryID, "api", "package.json", "example", "npm", "^1.2.3",
		observed, map[string]any{"direct": true},
	)
	if manifest.FactKind == "" || len(manifest.Payload) == 0 || manifest.IsTombstone {
		t.Fatalf("manifest dependency envelope incomplete or tombstone: %+v", manifest)
	}
	repo := PackageSourceRepositoryFact(RepositoryID, "api", "https://example.invalid/api.git", false, observed)
	if repo.FactKind == "" || len(repo.Payload) == 0 {
		t.Fatalf("source repository envelope incomplete: %+v", repo)
	}
}

func TestSecurityAlertEnvelopes(t *testing.T) {
	t.Parallel()

	mustEnvelope(t, "SecurityAlertEnvelope",
		SecurityAlertEnvelope("alert-1", RepositoryID, map[string]any{"state": "open"}), "alert-1")
	missing := SecurityAlertEnvelopeMissingRepositoryID("alert-2", map[string]any{"state": "open"})
	mustEnvelope(t, "SecurityAlertEnvelopeMissingRepositoryID", missing, "alert-2")
	if got, ok := missing.Payload["repository_id"]; ok && got != "" {
		t.Fatalf("repository_id = %v, want missing or empty", got)
	}
}

func TestBoolPtrAndStringSliceContains(t *testing.T) {
	t.Parallel()

	if got := BoolPtr(true); got == nil || !*got {
		t.Fatalf("BoolPtr(true) = %v, want pointer to true", got)
	}
	if !StringSliceContains([]string{"a", "b"}, "b") {
		t.Fatal("StringSliceContains missed a present value")
	}
	if StringSliceContains([]string{"a"}, "b") {
		t.Fatal("StringSliceContains matched an absent value")
	}
}
