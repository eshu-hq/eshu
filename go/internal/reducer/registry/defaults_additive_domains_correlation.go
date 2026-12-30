// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicd/run"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/divergence"
	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/search/documents"
	tfconfigstate "github.com/eshu-hq/eshu/go/internal/reducer/terraform/drift"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/handle"
)

// appendCorrelationCoreAdditiveDomains registers the source-neutral correlation
// and evidence domains that depend on the fact loader plus a single dedicated
// writer: config-state drift, the eshu search document, package-source and
// code-import correlation, container image identity, CI/CD run correlation, and
// the service catalog. Each registration is gated on its writer/loader so the
// runtime never registers a domain that has no durable publication path. The
// helper preserves the append order of the original monolithic
// appendAdditiveDomainDefinitions; registration is keyed by Domain so order is
// not runtime-observable, but the verbatim order keeps the split reviewable.
func appendCorrelationCoreAdditiveDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.TerraformBackendResolver != nil &&
		handlers.DriftEvidenceLoader != nil &&
		handlers.DriftWriter != nil &&
		handlers.DriftLogger != nil {
		drift := configStateDriftDomainDefinition()
		drift.Handler = tfconfigstate.TerraformConfigStateDriftHandler{
			Resolver:       handlers.TerraformBackendResolver,
			EvidenceLoader: handlers.DriftEvidenceLoader,
			Instruments:    handlers.Instruments,
			Logger:         handlers.DriftLogger,
			Writer:         handlers.DriftWriter,
		}
		definitions = append(definitions, drift)
	}
	if handlers.DriftedCandidateLoader != nil && handlers.DriftedFindingWriter != nil {
		drifted := codeDriftedDomainDefinition()
		drifted.Handler = divergence.CodeDriftedHandler{
			Loader:      handlers.DriftedCandidateLoader,
			Writer:      handlers.DriftedFindingWriter,
			Instruments: handlers.Instruments,
			Logger:      handlers.DriftedLogger,
		}
		definitions = append(definitions, drifted)
	}
	if handlers.EshuSearchDocumentSourceLoader != nil && handlers.EshuSearchDocumentWriter != nil {
		searchDocument := eshuSearchDocumentDomainDefinition()
		searchDocument.Handler = documents.EshuSearchDocumentHandler{
			Loader:          handlers.EshuSearchDocumentSourceLoader,
			Writer:          handlers.EshuSearchDocumentWriter,
			GenerationCheck: handlers.EshuSearchDocumentGenerationCheck,
			Instruments:     handlers.Instruments,
			Logger:          handlers.EshuSearchDocumentLogger,
		}
		definitions = append(definitions, searchDocument)
	}
	if handlers.FactLoader != nil && handlers.PackageWriter != nil {
		packageSource := packageSourceCorrelationDomainDefinition()
		packageSource.Handler = correlation.PackageSourceHandler{
			FactLoader:                 handlers.FactLoader,
			Writer:                     handlers.PackageWriter,
			Instruments:                handlers.Instruments,
			AdmissionDecisionWriter:    handlers.AdmissionDecisionWriter,
			AdmissionDecisionNow:       handlers.AdmissionDecisionNow,
			RepoDependencyIntentWriter: handlers.RepoDependencyIntentWriter,
			ProvenanceEdgeWriter:       handlers.PackageProvenanceEdgeWriter,
		}
		definitions = append(definitions, packageSource)
	}
	if ownershipLoader, ok := dependency.CodeImportOwnershipLoader(handlers.FactLoader); ok &&
		handlers.RepoDependencyIntentWriter != nil {
		codeImport := codeImportRepoEdgeDomainDefinition()
		codeImport.Handler = dependency.CodeImportRepoEdgeHandler{
			FactLoader:                 handlers.FactLoader,
			OwnershipLoader:            ownershipLoader,
			ManifestOwnerLoader:        dependency.InTreeManifestOwnerLoader(handlers.FactLoader),
			RepoDependencyIntentWriter: handlers.RepoDependencyIntentWriter,
			Instruments:                handlers.Instruments,
			Tracer:                     handlers.Tracer,
		}
		definitions = append(definitions, codeImport)
	}
	if handlers.FactLoader != nil && handlers.ContainerImageIdentityWriter != nil {
		imageIdentity := containerImageIdentityDomainDefinition()
		imageIdentity.Handler = identity.ContainerImageIdentityHandler{
			FactLoader:                handlers.FactLoader,
			Writer:                    handlers.ContainerImageIdentityWriter,
			Instruments:               handlers.Instruments,
			ProvenanceEdgeWriter:      handlers.ContainerImageProvenanceEdgeWriter,
			DerivedFromEdgeWriter:     handlers.ContainerImageDerivedFromEdgeWriter,
			GenerationCheck:           handlers.ContainerImageIdentityGenerationCheck,
			EpochLoader:               handlers.ContainerImageIdentityEpochLoader,
			ReopenFingerprintRecorder: handlers.ContainerImageIdentityReopenRecorder,
		}
		definitions = append(definitions, imageIdentity)
	}
	if handlers.FactLoader != nil && handlers.CICDRunCorrelationWriter != nil {
		cicdRun := cicdRunCorrelationDomainDefinition()
		handler := run.CICDRunCorrelationHandler{
			FactLoader:           handlers.FactLoader,
			Writer:               handlers.CICDRunCorrelationWriter,
			Instruments:          handlers.Instruments,
			ProvenanceEdgeWriter: handlers.ContainerImageProvenanceEdgeWriter,
			ProducerReadiness:    handlers.CrossScopeProducerReadiness,
			ReadinessWaits:       handlers.ReadinessWaits,
			Logger:               handlers.CrossScopeReadinessLogger,
		}
		if handlers.SupplyChainReadModelProjector != nil {
			handler.ReadModelProjector = handlers.SupplyChainReadModelProjector
		}
		if handlers.SupplyChainGraphProjector != nil {
			handler.GraphProjector = handlers.SupplyChainGraphProjector
		}
		cicdRun.Handler = handler
		definitions = append(definitions, cicdRun)
	}
	if handlers.FactLoader != nil && handlers.ServiceCatalogCorrelationWriter != nil {
		serviceCatalog := serviceCatalogCorrelationDomainDefinition()
		serviceCatalog.Handler = service.ServiceCatalogCorrelationHandler{
			FactLoader:                   handlers.FactLoader,
			Writer:                       handlers.ServiceCatalogCorrelationWriter,
			MaterializationWriter:        handlers.ServiceMaterializationWriter,
			ReopenFingerprintRecorder:    handlers.ServiceCatalogCorrelationReopenFingerprintRecorder,
			DeploymentRelationshipLoader: serviceCatalogDeploymentRelationshipLoader(handlers),
			RuntimeInstanceLoader:        serviceCatalogRuntimeInstanceLoader(handlers),
			RuntimeProducerReadiness:     handlers.ServiceRuntimeProducerReadiness,
			Logger:                       handlers.CrossScopeReadinessLogger,
			DocumentationEvidenceLoader:  serviceCatalogDocumentationEvidenceLoader(handlers),
			IncidentEvidenceLoader:       serviceCatalogIncidentEvidenceLoader(handlers),
			VulnerabilityEvidenceLoader:  serviceCatalogVulnerabilityEvidenceLoader(handlers),
			Instruments:                  handlers.Instruments,
			ScopeRepos:                   handlers.ScopeRepos,
			WorkloadLookup:               handle.SiblingLookupOrNil(handlers.WorkloadSiblingLookup),
		}
		definitions = append(definitions, serviceCatalog)
	}
	return definitions
}
