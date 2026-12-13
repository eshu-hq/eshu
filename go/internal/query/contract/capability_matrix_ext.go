// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"github.com/eshu-hq/eshu/go/internal/query/cicd"
	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	queryownership "github.com/eshu-hq/eshu/go/internal/query/ownership"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
)

// This file holds capability support entries that no longer fit in
// contract_capability_matrix.go (that file sits at the repo's 500-line cap;
// golang-engineering skill). init() appends these entries to the
// package-level capabilityMatrix var; Go completes every package-level
// variable initializer (including capabilityMatrix's map literal in
// contract_capability_matrix.go) before running any init() function, so this
// merge is safe regardless of file compilation order.
func init() {
	register(codequery.CompareCodePathsCapability, capabilitySupport{
		// POST /api/v0/code/call-chain/compare (#6838) enumerates distinct
		// simple paths with a bounded Go BFS over anchored one-hop reads.
		// The read is backend-identical across local profiles, so
		// full-stack is supported like the sibling call-chain path; only
		// production stays unsupported until remote validation lands in
		// #6840.
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &truthExact,
		LocalFullStackMax:     &truthExact,
		ProductionMax:         nil,
		RequiredProfile:       ProfileLocalAuthoritative,
	})
	register("reachability.java.value_flow", capabilitySupport{
		// Java value-flow reachability is operationally gated by
		// ESHU_EMIT_DATAFLOW (off by default), so it is unsupported in every
		// profile here, mirroring the other value-flow ecosystems (#3069).
		// The gated overlay maturity lives in specs/capability-catalog.v1.yaml.
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: nil,
		LocalFullStackMax:     nil,
		ProductionMax:         nil,
	})
	register("reachability.csharp.value_flow", capabilitySupport{
		// C# value-flow reachability is operationally gated by
		// ESHU_EMIT_DATAFLOW (off by default), so it is unsupported in every
		// profile here, mirroring the other value-flow ecosystems (#3069).
		// The gated overlay maturity lives in specs/capability-catalog.v1.yaml.
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: nil,
		LocalFullStackMax:     nil,
		ProductionMax:         nil,
	})
	register("codeowners.ownership.list", capabilitySupport{
		// GET /api/v0/codeowners/ownership (issue #5419 Phase 4) reads the
		// Phase 3 DECLARES_CODEOWNER graph edges plus, for effective_owner,
		// the reducer's service-catalog correlation store -- both require the
		// authoritative graph/store profile.
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &truthExact,
		LocalFullStackMax:     &truthExact,
		ProductionMax:         &truthExact,
		RequiredProfile:       ProfileLocalAuthoritative,
	})
	register("symbol_graph.language_entities", capabilitySupport{
		// POST /api/v0/code/language-query (#5761) had no capability of its
		// own before this entry. Its MCP tool, execute_language_query, is
		// already bound to five symbol_graph.* facets (decorators,
		// argument_names, class_methods, imports, inheritance), but each of
		// those names one specific semantic facet, not "look up entities of
		// kind K in language L" -- the route's actual behavior. Reusing one of
		// them would gate the whole route on a facet it may not even be
		// exercising for a given call, and code_symbol.go already owns
		// code_search.symbol_lookup for a different route
		// (POST /api/v0/code/symbols/search), so sharing it here would let one
		// id gate two unrelated routes with different failure semantics. This
		// capability names the route itself. Content-only entity kinds are
		// servable without a graph sidecar (derived truth), so
		// local_lightweight is supported; graph-backed and graph-first entity
		// kinds need the graph sidecar for exact truth.
		LocalLightweightMax:   &truthDerived,
		LocalAuthoritativeMax: &truthExact,
		LocalFullStackMax:     &truthExact,
		ProductionMax:         &truthExact,
		// #5761 F1: local_authoritative is the first tier with a graph
		// sidecar (required_runtime: local_host_plus_graph), so it is the
		// correct answer from querycontract.RequiredProfile for the
		// graph-only-entity-kind 501 residue at language_queries.go. Without
		// this it falls through to its ProfileLocalFullStack default, which
		// overstates the tier an operator needs and contradicts this row's
		// own local_lightweight: supported entry for every other entity
		// kind.
		RequiredProfile: ProfileLocalAuthoritative,
	})
	// GET /api/v0/repository/manifest-dependencies (#10660) reads declared
	// manifest dependencies from active-generation git content-entity facts.
	// The row registers Support() from the manifest package, the single
	// declaration of this capability, so the matrix cannot drift from the
	// handler's own gate.
	register(manifest.Capability, manifest.Support())
	// POST /api/v0/ownership/resolve (#12463) joins cloud/OCI/repository
	// selectors to owning Git repositories and CODEOWNERS in one bounded batch.
	register(queryownership.Capability, queryownership.Support())
	// Fleet incident and PagerDuty read-model endpoints (#12237).
	register(incident.CapabilityListIncidents, incident.FleetCapabilitySupport())
	register(incident.CapabilityListPagerDutyServices, incident.FleetCapabilitySupport())
	register(incident.CapabilityListEscalationPolicies, incident.FleetCapabilitySupport())
	register(incident.CapabilityGetOnCallSchedule, incident.FleetCapabilitySupport())
	// Supply-chain and CI/CD migration 497 current-state read-model endpoints (#12259).
	register(supplyreadmodel.CapabilitySBOMComponents, supplyreadmodel.CapabilitySupport())
	register(supplyreadmodel.CapabilityCodeScanningAlerts, supplyreadmodel.CapabilitySupport())
	register(supplyreadmodel.CapabilitySecretScanningAlerts, supplyreadmodel.CapabilitySupport())
	register(cicd.CapabilityRuns, cicd.ReadModelSupport())
	register(cicd.CapabilityDeployments, cicd.ReadModelSupport())
}
