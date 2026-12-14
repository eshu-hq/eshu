// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

// replatformingPlanReadinessCapability is the provider-neutral capability that
// describes replatforming plan and readiness behavior over the source-state
// taxonomy. It is declared before its serving route/tool lands so the truth
// contract, capability matrix, and profile gating are fixed first. Lightweight
// local runtime cannot materialize the reducer-owned evidence the plan needs,
// so that profile returns unsupported_capability rather than a downgraded plan.
const replatformingPlanReadinessCapability = "replatforming.plan.readiness"

// replatformingSelectorInventoryCapability identifies the bounded active AWS
// collector-scope inventory used to choose an honest replatforming review
// anchor. It is distinct from plan composition so operators can attribute
// selector discovery latency and missing collector evidence independently.
const replatformingSelectorInventoryCapability = "replatforming.selector_inventory"

// replatformingPostureCapability and replatformingRogueResourcesCapability
// gate the graph-backed IaC coverage posture and the unmanaged CloudResource
// page (GET /api/v0/replatforming/posture and
// GET /api/v0/replatforming/rogue-resources). Their matrix rows live in
// specs/capability-matrix/replatforming-posture.v1.yaml.
const (
	replatformingPostureCapability        = "replatforming.posture"
	replatformingRogueResourcesCapability = "replatforming.rogue_resources"
)

func init() {
	for _, capability := range []string{replatformingPostureCapability, replatformingRogueResourcesCapability} {
		register(capability, capabilitySupport{
			LocalLightweightMax:   nil,
			LocalAuthoritativeMax: &truthDerived,
			LocalFullStackMax:     &truthDerived,
			ProductionMax:         &truthDerived,
			RequiredProfile:       ProfileLocalAuthoritative,
		})
	}
	register(replatformingPlanReadinessCapability, capabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &truthDerived,
		LocalFullStackMax:     &truthDerived,
		ProductionMax:         &truthDerived,
		RequiredProfile:       ProfileLocalAuthoritative,
	})
	register(replatformingSelectorInventoryCapability, capabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &truthDerived,
		LocalFullStackMax:     &truthDerived,
		ProductionMax:         &truthDerived,
		RequiredProfile:       ProfileLocalAuthoritative,
	})
}
