// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestRetirementPlanRetractsRepositoryAnchoredSupplyChainNodes pins the #12258
// split. CIRun, CIDeployment, and SecurityAlert nodes carry the owning
// repository_id, so repository retirement must retract them through the G5w
// repo-anchored cascade: G6 only demotes the Repository node, so no
// Repository delete would ever detach them. SBOMDocument and Attestation
// hang off digest-keyed ContainerImage nodes shared across repositories, so
// their domain stays outside repository retirement and the reason must say
// what retracts them instead.
func TestRetirementPlanRetractsRepositoryAnchoredSupplyChainNodes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		domain reducercontract.Domain
		class  RetireDomainClass
		cites  []string
	}{
		{
			reducercontract.DomainCICDRunCorrelation, RetireDomainRetractByRepo,
			[]string{"CIRun", "CIDeployment", "repository_id", "G5w", "BuildRetirementWorkloadRetractStatements"},
		},
		{
			reducercontract.DomainSecurityAlertReconciliation, RetireDomainRetractByRepo,
			[]string{"SecurityAlert", "repository_id", "G5w", "BuildRetirementWorkloadRetractStatements"},
		},
		{
			reducercontract.DomainSBOMAttestationAttachment, RetireDomainNotRepositoryScoped,
			[]string{"SBOMDocument", "Attestation", "ContainerImage", "tombstone"},
		},
	} {
		entry, ok := RetirementDomainPlanFor(tc.domain)
		if !ok {
			t.Fatalf("RetirementDomainPlanFor missing %q", tc.domain)
		}
		if entry.Class != tc.class {
			t.Errorf("%s class = %q, want %q", tc.domain, entry.Class, tc.class)
		}
		for _, cite := range tc.cites {
			if !strings.Contains(entry.Reason, cite) {
				t.Errorf("%s reason %q does not cite %q", tc.domain, entry.Reason, cite)
			}
		}
		if strings.Contains(entry.Reason, "G5 DETACH DELETE of the Repository") {
			t.Errorf("%s reason %q cites a Repository delete; G6 only demotes the node", tc.domain, entry.Reason)
		}
	}
}
