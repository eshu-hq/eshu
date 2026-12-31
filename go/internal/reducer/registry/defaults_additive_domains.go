// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
)

// appendAdditiveDomainDefinitions registers the source-neutral and graph-write
// domains that are only wired when their explicit handler dependencies are
// provided. Each registration is gated on its writer/loader because registering a
// domain without its handler would silently drop every intent it owns before the
// work reached the graph or read model. Keeping these here, separate from the
// default-catalog wiring in implementedDefaultDomainDefinitions, keeps each file
// focused and under the package size budget.
//
// The per-domain registrations are grouped into themed sibling helpers
// (defaults_additive_domains_*.go) so no single file or function exceeds the
// repository size budget. The helpers run in the same sequence the registrations
// originally appeared; registration is keyed by Domain in Registry.Register, so
// the append order is not runtime-observable, but the verbatim order keeps the
// split reviewable against the original monolith.
func appendAdditiveDomainDefinitions(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	definitions = appendCorrelationCoreAdditiveDomains(definitions, handlers)
	definitions = appendSupplyChainCorrelationAdditiveDomains(definitions, handlers)
	definitions = appendSecretsAndDriftAdditiveDomains(definitions, handlers)
	definitions = appendCloudResourceNodeAdditiveDomains(definitions, handlers)
	definitions = appendCloudRelationshipAdditiveDomains(definitions, handlers)
	definitions = appendCloudPostureEdgeAdditiveDomains(definitions, handlers)
	definitions = appendSSMHostAdditiveDomains(definitions, handlers)
	definitions = appendIncidentAndCodeEvidenceAdditiveDomains(definitions, handlers)
	definitions = appendCrossplaneAdditiveDomains(definitions, handlers)
	definitions = appendRulePackDomains(definitions, handlers)
	return definitions
}

// serviceCatalogDeploymentRelationshipLoader returns the corpus-fenced
// resolved-relationship loader used to materialize the service deployment
// (#1985) and dependencies (#1987) evidence families, or nil when the families
// cannot be sourced. The families are only wired when both the service
// generation lineage writer is present and the configured resolved-relationship
// loader exposes the fused single-snapshot fenced read, so evidence is purely
// additive and never blocks the Stage-1 ownership lineage. A loader with only
// the unfenced by-repos read is deliberately NOT wired (#7258): that read omits
// a retired-or-pending scope's rows, and a service generation built from it
// supersedes the prior one with spurious removed evidence. The same
// nil-tolerant assertion pattern is used by the correlated workload projection
// input loader.
func serviceCatalogDeploymentRelationshipLoader(
	handlers DefaultHandlers,
) reducercorr.CorpusFencedResolvedRelationshipLoader {
	if handlers.ServiceMaterializationWriter == nil || handlers.ResolvedRelationshipLoader == nil {
		return nil
	}
	fenced, ok := handlers.ResolvedRelationshipLoader.(reducercorr.CorpusFencedResolvedRelationshipLoader)
	if !ok {
		return nil
	}
	return fenced
}

// The service catalog handler asserts the restricted read at runtime with a
// silent global-fence fallback, so a signature drift between the reducer
// root's restricted loader and the service catalog's local declaration would
// only show up as over-waiting. These assertions pin the two declarations
// structurally identical at compile time instead (#10877 review P3). The
// fingerprinted pair carries the same risk for fingerprint recording: a
// drifted local declaration would satisfy only test stubs while the
// production store satisfies neither, silently disabling the reopen gate.
var (
	_ service.RestrictedCorpusFencedResolvedRelationshipLoader                  = reducercorr.RestrictedCorpusFencedResolvedRelationshipLoader(nil)
	_ reducercorr.RestrictedCorpusFencedResolvedRelationshipLoader              = service.RestrictedCorpusFencedResolvedRelationshipLoader(nil)
	_ service.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader     = reducercorr.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader(nil)
	_ reducercorr.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader = service.FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader(nil)
)

// serviceCatalogRuntimeInstanceLoader returns the repository-scoped runtime
// instance loader used to materialize the service runtime evidence family
// (#1986), or nil when the family cannot be sourced. The family is only wired
// when the service generation lineage writer, a runtime instance loader, and
// the runtime producer readiness fence are all configured, so runtime evidence
// is purely additive and never blocks the ownership/deployment lineage. A
// loader without the fence is deliberately NOT wired (#7816): read while the
// repository's workload_materialization work is in flight, it returns no
// WorkloadInstance rows and the handler commits an empty runtime family that
// nothing repairs.
func serviceCatalogRuntimeInstanceLoader(
	handlers DefaultHandlers,
) service.RepositoryScopedRuntimeInstanceLoader {
	if handlers.ServiceMaterializationWriter == nil || handlers.ServiceRuntimeInstanceLoader == nil ||
		handlers.ServiceRuntimeProducerReadiness == nil {
		return nil
	}
	return handlers.ServiceRuntimeInstanceLoader
}

// serviceCatalogDocumentationEvidenceLoader returns the service-scoped
// documentation evidence loader used to materialize the service docs evidence
// family (#1988), or nil when the family cannot be sourced. The family is only
// wired when both the service generation lineage writer is present and a
// documentation evidence loader is configured, so docs evidence is purely
// additive and never blocks the ownership/deployment/runtime/dependencies
// lineage.
func serviceCatalogDocumentationEvidenceLoader(
	handlers DefaultHandlers,
) service.ServiceScopedDocumentationEvidenceLoader {
	if handlers.ServiceMaterializationWriter == nil || handlers.ServiceDocumentationEvidenceLoader == nil {
		return nil
	}
	return handlers.ServiceDocumentationEvidenceLoader
}

// serviceCatalogVulnerabilityEvidenceLoader returns the repository-scoped
// supply-chain advisory loader used to materialize the service vulnerabilities
// evidence family (#1990, #2127), or nil when the family cannot be sourced. The
// family is only wired when both the service generation lineage writer is present
// and a supply-chain advisory loader is configured, so vulnerabilities evidence is
// purely additive and never blocks the ownership/deployment/runtime/dependencies/
// docs lineage.
func serviceCatalogVulnerabilityEvidenceLoader(
	handlers DefaultHandlers,
) service.ServiceVulnerabilityAdvisoryLoader {
	if handlers.ServiceMaterializationWriter == nil || handlers.ServiceVulnerabilityAdvisoryLoader == nil {
		return nil
	}
	return handlers.ServiceVulnerabilityAdvisoryLoader
}
