// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	kubernetescorrelation "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/alert"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/sbom"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
)

// appendSupplyChainCorrelationAdditiveDomains registers the observability,
// kubernetes, and supply-chain correlation domains: observability coverage,
// kubernetes correlation, SBOM attestation attachment, supply-chain impact, and
// security-alert reconciliation. Each registration is gated on the fact loader
// plus its dedicated writer so the runtime never registers a domain without a
// durable publication path. Append order matches the original monolithic
// appendAdditiveDomainDefinitions; registration is keyed by Domain so order is
// not runtime-observable.
func appendSupplyChainCorrelationAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.FactLoader != nil && handlers.ObservabilityCoverageCorrelationWriter != nil {
		observability := observabilityCoverageCorrelationDomainDefinition()
		observability.Handler = coverage.ObservabilityCoverageCorrelationHandler{
			FactLoader:      handlers.FactLoader,
			Writer:          handlers.ObservabilityCoverageCorrelationWriter,
			AssetsProjector: handlers.ObservabilityAssetsProjector,
			// #12236: without the topology writer the handler stays
			// graph-free and observability-only scopes never materialize
			// in Neo4j (they never pass the materialization claim gate).
			// TestImplementedDefaultDomainDefinitionsCarriesObservabilityTopologyWriter
			// fails if this line is dropped.
			TopologyWriter: handlers.ObservabilityTopologyWriter,
			// #12977: without the sibling target loader the handler stays
			// single-scope and cloudwatch-slice alarms never resolve
			// cross-service targets.
			CrossScopeTargets: handlers.ObservabilityCoverageCrossScopeTargets,
			Instruments:       handlers.Instruments,
		}
		definitions = append(definitions, observability)
	}
	if handlers.FactLoader != nil && handlers.KubernetesCorrelationWriter != nil {
		kubernetes := kubernetesCorrelationDomainDefinition()
		kubernetes.Handler = kubernetescorrelation.KubernetesCorrelationHandler{
			FactLoader:  handlers.FactLoader,
			Writer:      handlers.KubernetesCorrelationWriter,
			Instruments: handlers.Instruments,
		}
		definitions = append(definitions, kubernetes)
	}
	if handlers.FactLoader != nil && handlers.SBOMAttestationAttachmentWriter != nil {
		attachments := sbomAttestationAttachmentDomainDefinition()
		handler := sbom.SBOMAttestationAttachmentHandler{
			FactLoader:  handlers.FactLoader,
			Writer:      handlers.SBOMAttestationAttachmentWriter,
			Instruments: handlers.Instruments,
		}
		if handlers.SupplyChainReadModelProjector != nil {
			handler.ComponentProjector = handlers.SupplyChainReadModelProjector
		}
		if handlers.SupplyChainGraphProjector != nil {
			handler.GraphProjector = handlers.SupplyChainGraphProjector
		}
		attachments.Handler = handler
		definitions = append(definitions, attachments)
	}
	// #7142: registration requires the fencing-token issuer as well as the
	// writer. A writer with no issuer would either fail every pass or, worse,
	// be papered over with a token-less write that leaves the stale-pass fence
	// inert, so the domain stays unregistered instead (the same gate
	// aws_cloud_runtime_drift applies).
	if handlers.FactLoader != nil && handlers.SupplyChainImpactWriter != nil &&
		handlers.SupplyChainImpactFencingTokenIssuer != nil {
		impact := supplyChainImpactDomainDefinition()
		impact.Handler = supplychaincore.SupplyChainImpactHandler{
			// #11087: provenance bound on criteria-to-CVE transitive
			// expansion. One-line rollback: delete this line; nil keeps the
			// prior unbounded semantics.
			CriteriaExpansionBound: &supplychaincore.SupplyChainImpactCriteriaExpansionBound{},
			// #11097: provenance bound on package-to-CVE transitive expansion.
			// Independent of CriteriaExpansionBound so each rollback stays a
			// one-line delete; nil keeps the prior unbounded semantics.
			PackageExpansionBound:           &supplychaincore.SupplyChainImpactPackageExpansionBound{},
			FactLoader:                      handlers.FactLoader,
			Writer:                          handlers.SupplyChainImpactWriter,
			AuthorizedEvidenceLoader:        handlers.SupplyChainImpactAuthorizedEvidenceLoader,
			RequireAuthorizedEvidenceLoader: handlers.RequireSupplyChainImpactAuthorizedEvidenceLoader,
			FencingTokenIssuer:              handlers.SupplyChainImpactFencingTokenIssuer,
			FanOut:                          handlers.SupplyChainImpactFanOut,
			AssetDirtyTriggers:              handlers.SupplyChainImpactAssetDirtyTriggers,
			CatalogAssetIndex:               handlers.SupplyChainImpactCatalogAssetIndex,
			AssetIndexBackfillEnabled:       handlers.SupplyChainImpactAssetIndexBackfillEnabled,
			AssetOwnedEvaluationEnabled:     handlers.SupplyChainImpactAssetOwnedEvaluationEnabled,
			VulnIntelCutoverEnabled:         handlers.SupplyChainImpactVulnIntelCutoverEnabled,
			GroupProjectionEnqueuer:         handlers.SupplyChainImpactGroupProjectionEnqueuer,
			Tracer:                          handlers.Tracer,
			Instruments:                     handlers.Instruments,
			ScopeRepos:                      handlers.ScopeRepos,
			WorkloadLookup:                  handle.SiblingLookupOrNil(handlers.WorkloadSiblingLookup),
			// #5709: supply_chain_impact is the second registered cross-scope
			// consumer. Being in crossscope.dependencyCatalog does not gate a
			// handler -- these two lines are what do, and
			// TestSupplyChainImpactRegistrationCarriesTheReadinessSeam fails if
			// either is dropped, because a nil seam means "no floor" and would
			// otherwise ship inert with every logic test still green.
			ProducerReadiness: handlers.CrossScopeProducerReadiness,
			ReadinessWaits:    handlers.ReadinessWaits,
			Logger:            handlers.CrossScopeReadinessLogger,
			// #11105: without the port an impact pass runs while its own
			// attachment is retrying and publishes without it.
			AttachmentReadiness: handlers.SupplyChainImpactAttachmentReadiness,
		}
		definitions = append(definitions, impact)
	}
	if handlers.FactLoader != nil && handlers.SecurityAlertReconciliationWriter != nil {
		securityAlerts := alert.SecurityAlertReconciliationDomainDefinition()
		handler := alert.SecurityAlertReconciliationHandler{
			FactLoader:                  handlers.FactLoader,
			Writer:                      handlers.SecurityAlertReconciliationWriter,
			Instruments:                 handlers.Instruments,
			ExtractManifestConsumptions: correlation.ExtractSecurityAlertManifestConsumptions,
			// #8827: without the readiness port the reconciliation spends a
			// counting attempt on a wait for its own producer and can give up
			// before supply_chain_impact finishes. The wiring tests fail when
			// either side of this line is dropped.
			ImpactProducerReadiness: handlers.SecurityAlertImpactProducerReadiness,
		}
		if handlers.SupplyChainReadModelProjector != nil {
			handler.ScanningAlertProjector = handlers.SupplyChainReadModelProjector
		}
		if handlers.SupplyChainGraphProjector != nil {
			handler.GraphProjector = handlers.SupplyChainGraphProjector
		}
		securityAlerts.Handler = handler
		definitions = append(definitions, securityAlerts)
	}
	return definitions
}
