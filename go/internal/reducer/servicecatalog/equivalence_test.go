// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package servicecatalog

import (
	"reflect"
	"testing"

	contractcontractreadinessx "github.com/eshu-hq/eshu/go/internal/contract/readiness"
)

var (
	_ = BuildServiceCatalogCorrelationDecisions
	_ = RuntimeProducerDomains
	_ = RuntimeSharedIntentProducerDomains
	_ = ResolveServiceCatalogWorkloadIDs
	_ = ServiceOwnershipEvidenceKey
	_ = ServiceEvidencePayloadHash
	_ = ServiceMaterializationGenerationID
	_ = ServiceDependencyEvidenceKey
	_ = ServiceDeploymentEvidenceKey
	_ = ServiceDocumentationEvidenceKey
	_ = ServiceIncidentEvidenceKey
	_ = ServiceRuntimeEvidenceKey
	_ = ServiceRuntimeEvidenceKeyFromIdentity
	_ = ServiceVulnerabilityEvidenceKey
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "RuntimeProducerState", want: reflect.TypeOf((*RuntimeProducerState)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationOutcome", want: reflect.TypeOf((*ServiceCatalogCorrelationOutcome)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationDecision", want: reflect.TypeOf((*ServiceCatalogCorrelationDecision)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationWrite", want: reflect.TypeOf((*ServiceCatalogCorrelationWrite)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationWriteResult", want: reflect.TypeOf((*ServiceCatalogCorrelationWriteResult)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationWriter", want: reflect.TypeOf((*ServiceCatalogCorrelationWriter)(nil)).Elem()},
		{name: "ServiceCatalogCorrelationHandler", want: reflect.TypeOf((*ServiceCatalogCorrelationHandler)(nil)).Elem()},
		{name: "RestrictedCorpusFencedResolvedRelationshipLoader", want: reflect.TypeOf((*RestrictedCorpusFencedResolvedRelationshipLoader)(nil)).Elem()},
		{name: "FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader", want: reflect.TypeOf((*FingerprintedRestrictedCorpusFencedResolvedRelationshipLoader)(nil)).Elem()},
		{name: "CorpusFencedResolvedRelationshipLoader", want: reflect.TypeOf((*CorpusFencedResolvedRelationshipLoader)(nil)).Elem()},
		{name: "RuntimeProducerReadiness", want: reflect.TypeOf((*RuntimeProducerReadiness)(nil)).Elem()},
		{name: "PostgresServiceCatalogCorrelationWriter", want: reflect.TypeOf((*PostgresServiceCatalogCorrelationWriter)(nil)).Elem()},
		{name: "ServiceOwnershipEvidence", want: reflect.TypeOf((*ServiceOwnershipEvidence)(nil)).Elem()},
		{name: "ServiceMaterializationWrite", want: reflect.TypeOf((*ServiceMaterializationWrite)(nil)).Elem()},
		{name: "ServiceMaterializationWriteResult", want: reflect.TypeOf((*ServiceMaterializationWriteResult)(nil)).Elem()},
		{name: "ServiceMaterializationWriter", want: reflect.TypeOf((*ServiceMaterializationWriter)(nil)).Elem()},
		{name: "ServiceDependencyEvidence", want: reflect.TypeOf((*ServiceDependencyEvidence)(nil)).Elem()},
		{name: "ServiceDeploymentEvidence", want: reflect.TypeOf((*ServiceDeploymentEvidence)(nil)).Elem()},
		{name: "ServiceScopedDocumentationEvidenceLoader", want: reflect.TypeOf((*ServiceScopedDocumentationEvidenceLoader)(nil)).Elem()},
		{name: "ServiceDocumentationRecord", want: reflect.TypeOf((*ServiceDocumentationRecord)(nil)).Elem()},
		{name: "ServiceDocumentationEvidence", want: reflect.TypeOf((*ServiceDocumentationEvidence)(nil)).Elem()},
		{name: "ServiceScopedIncidentEvidenceLoader", want: reflect.TypeOf((*ServiceScopedIncidentEvidenceLoader)(nil)).Elem()},
		{name: "ServiceIncidentRecord", want: reflect.TypeOf((*ServiceIncidentRecord)(nil)).Elem()},
		{name: "ServiceIncidentEvidence", want: reflect.TypeOf((*ServiceIncidentEvidence)(nil)).Elem()},
		{name: "RepositoryScopedRuntimeInstanceLoader", want: reflect.TypeOf((*RepositoryScopedRuntimeInstanceLoader)(nil)).Elem()},
		{name: "ServiceRuntimeInstance", want: reflect.TypeOf((*ServiceRuntimeInstance)(nil)).Elem()},
		{name: "ServiceRuntimeEvidence", want: reflect.TypeOf((*ServiceRuntimeEvidence)(nil)).Elem()},
		{name: "ServiceVulnerabilityAdvisoryLoader", want: reflect.TypeOf((*ServiceVulnerabilityAdvisoryLoader)(nil)).Elem()},
		{name: "ServiceVulnerabilityRecord", want: reflect.TypeOf((*ServiceVulnerabilityRecord)(nil)).Elem()},
		{name: "ServiceVulnerabilityEvidence", want: reflect.TypeOf((*ServiceVulnerabilityEvidence)(nil)).Elem()},
		{name: "ServiceMaterializationRow", want: reflect.TypeOf((*ServiceMaterializationRow)(nil)).Elem()},
		{name: "ServiceMaterializationTx", want: reflect.TypeOf((*ServiceMaterializationTx)(nil)).Elem()},
		{name: "ServiceMaterializationBeginner", want: reflect.TypeOf((*ServiceMaterializationBeginner)(nil)).Elem()},
		{name: "ServiceMaterializationSQLBeginner", want: reflect.TypeOf((*ServiceMaterializationSQLBeginner)(nil)).Elem()},
		{name: "ServiceMaterializationSQLTx", want: reflect.TypeOf((*ServiceMaterializationSQLTx)(nil)).Elem()},
		{name: "PostgresServiceMaterializationWriter", want: reflect.TypeOf((*PostgresServiceMaterializationWriter)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ServiceCatalogCorrelationExact,
		ServiceCatalogCorrelationDerived,
		ServiceCatalogCorrelationAmbiguous,
		ServiceCatalogCorrelationUnresolved,
		ServiceCatalogCorrelationStale,
		ServiceCatalogCorrelationRejected,
		ServiceCatalogCorrelationResolutionNotReadyFailureClass,
		RuntimeNotReadyFailureClass,
		RuntimeReadinessReady,
		RuntimeReadinessNoProducer,
		RuntimeReadinessDeferred,
		RuntimeReadinessBoundExceeded,
		ServiceEvidenceFamilyOwnership,
		ServiceEvidenceFamilyDeployment,
		ServiceEvidenceFamilyRuntime,
		ServiceEvidenceFamilyDependencies,
		ServiceEvidenceFamilyDocs,
		ServiceEvidenceFamilyIncidents,
		ServiceEvidenceFamilyVulnerabilities,
		ServiceMaterializationStatusPending,
		ServiceMaterializationStatusActive,
		ServiceMaterializationStatusSuperseded,
		ServiceCatalogHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*RuntimeProducerState)(nil)).Elem(), reflect.TypeOf((*contractcontractreadinessx.RuntimeProducerState)(nil)).Elem(); got != want {
		t.Errorf("RuntimeProducerState = %v, want identical to contract RuntimeProducerState = %v", got, want)
	}
}
