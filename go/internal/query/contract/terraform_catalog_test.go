// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"slices"
	"testing"
)

func TestCanonicalCapabilityOrderIncludesTerraformCatalog(t *testing.T) {
	t.Parallel()

	for _, id := range []string{
		"terraform_catalog.providers.list",
		"terraform_catalog.modules.list",
		"security.toxic_combinations.list",
		"security.findings.list",
		"security.findings.summary",
		"security.cve.correlation",
		"security.posture.summary",
		"security.remediation.top_actions",
		"security.remediation.resources",
		"security.network.security_groups",
		"security.edge.cloudflare",
		"platform_impact.host_blast_radius",
	} {
		if !slices.Contains(canonicalCapabilityOrder, id) {
			t.Fatalf("canonicalCapabilityOrder missing %q", id)
		}
	}
}
