// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package node

import (
	"strings"
	"testing"
)

func TestRepoRelationshipEdgeTemplatesParameterizeReason(t *testing.T) {
	t.Parallel()

	const staleReason = "Runtime services list declares repository dependency"

	cases := []struct {
		name     string
		template string
		wantExpr string
	}{
		{"CanonicalDeploysFrom", CanonicalDeploysFromRepoRelationshipUpsertCypher, "rel.reason = $reason"},
		{"CanonicalDiscoversConfigIn", CanonicalDiscoversConfigInRepoRelationshipUpsertCypher, "rel.reason = $reason"},
		{"CanonicalProvisionsDependencyFor", CanonicalProvisionsDependencyForRepoRelationshipUpsertCypher, "rel.reason = $reason"},
		{"CanonicalUsesModule", CanonicalUsesModuleRepoRelationshipUpsertCypher, "rel.reason = $reason"},
		{"CanonicalReadsConfigFrom", CanonicalReadsConfigFromRepoRelationshipUpsertCypher, "rel.reason = $reason"},
		{"BatchDeploysFrom", BatchCanonicalDeploysFromRepoRelationshipUpsertCypher, "rel.reason = row.reason"},
		{"BatchDiscoversConfigIn", BatchCanonicalDiscoversConfigInRepoRelationshipUpsertCypher, "rel.reason = row.reason"},
		{"BatchProvisionsDependencyFor", BatchCanonicalProvisionsDependencyForRepoRelationshipUpsertCypher, "rel.reason = row.reason"},
		{"BatchUsesModule", BatchCanonicalUsesModuleRepoRelationshipUpsertCypher, "rel.reason = row.reason"},
		{"BatchReadsConfigFrom", BatchCanonicalReadsConfigFromRepoRelationshipUpsertCypher, "rel.reason = row.reason"},
	}

	for _, tc := range cases {
		if strings.Contains(tc.template, staleReason) {
			t.Errorf("%s still hardcodes stale reason %q", tc.name, staleReason)
		}
		if !strings.Contains(tc.template, tc.wantExpr) {
			t.Errorf("%s missing %q", tc.name, tc.wantExpr)
		}
	}
}
