// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"reflect"
	"testing"

	contractcontractreadinessx "github.com/eshu-hq/eshu/go/internal/contract/readiness"
)

var (
	_ = BuildSecurityAlertReconciliations
	_ = BuildSecurityAlertReconciliationsWithQuarantine
	_ = ExtractSecurityAlertConsumptions
	_ = SecurityAlertPackageNameCandidates
	_ = ExtractProviderSecurityAlertsWithQuarantine
	_ = ExtractProviderSecurityAlerts
	_ = SecurityAlertReconciliationDomainDefinition
	_ = PersistedImpactWaitOutcomes
	_ = ExactSecurityAlertConsumptions
	_ = SelectSecurityAlertConsumption
	_ = SecurityAlertRepositoryScopeMatches
	_ = SecurityAlertSupportsKeyMatches
	_ = SecurityAlertIDMatches
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ImpactProducerState", want: reflect.TypeOf((*ImpactProducerState)(nil)).Elem()},
		{name: "ImpactProducerReadiness", want: reflect.TypeOf((*ImpactProducerReadiness)(nil)).Elem()},
		{name: "SecurityAlertGraphProjector", want: reflect.TypeOf((*SecurityAlertGraphProjector)(nil)).Elem()},
		{name: "SecurityAlertReconciliationDecision", want: reflect.TypeOf((*SecurityAlertReconciliationDecision)(nil)).Elem()},
		{name: "ManifestConsumptionExtractor", want: reflect.TypeOf((*ManifestConsumptionExtractor)(nil)).Elem()},
		{name: "SecurityAlertReconciliationFactFilter", want: reflect.TypeOf((*SecurityAlertReconciliationFactFilter)(nil)).Elem()},
		{name: "SecurityAlertReconciliationHandler", want: reflect.TypeOf((*SecurityAlertReconciliationHandler)(nil)).Elem()},
		{name: "SecurityAlertReconciliationStatus", want: reflect.TypeOf((*SecurityAlertReconciliationStatus)(nil)).Elem()},
		{name: "SecurityAlertReconciliationMissingEvidence", want: reflect.TypeOf((*SecurityAlertReconciliationMissingEvidence)(nil)).Elem()},
		{name: "ProviderSecurityAlert", want: reflect.TypeOf((*ProviderSecurityAlert)(nil)).Elem()},
		{name: "SecurityAlertConsumption", want: reflect.TypeOf((*SecurityAlertConsumption)(nil)).Elem()},
		{name: "SecurityAlertImpact", want: reflect.TypeOf((*SecurityAlertImpact)(nil)).Elem()},
		{name: "SecurityAlertReconciliationWrite", want: reflect.TypeOf((*SecurityAlertReconciliationWrite)(nil)).Elem()},
		{name: "SecurityAlertReconciliationWriteResult", want: reflect.TypeOf((*SecurityAlertReconciliationWriteResult)(nil)).Elem()},
		{name: "SecurityAlertReconciliationWriter", want: reflect.TypeOf((*SecurityAlertReconciliationWriter)(nil)).Elem()},
		{name: "PostgresSecurityAlertReconciliationWriter", want: reflect.TypeOf((*PostgresSecurityAlertReconciliationWriter)(nil)).Elem()},
		{name: "ScanningAlertProjector", want: reflect.TypeOf((*ScanningAlertProjector)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ImpactNotReadyFailureClass,
		ImpactWaitDeferredInFlight,
		ImpactWaitGaveUpUnmatched,
		ImpactWaitGaveUpBoundExceeded,
		ImpactWaitProducerSettled,
		SecurityAlertReconciliationMatched,
		SecurityAlertReconciliationUnmatched,
		SecurityAlertReconciliationStale,
		SecurityAlertReconciliationDismissed,
		SecurityAlertReconciliationFixed,
		SecurityAlertReconciliationProviderOnly,
		SecurityAlertReconciliationUnsupported,
		SecurityAlertReconciliationAmbiguous,
		PackageRegistryHandleBinding,
		ReducerDerivedBuildSecurityAlertReconciliationsBinding,
		SecurityAlertHandleBinding,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*ImpactProducerState)(nil)).Elem(), reflect.TypeOf((*contractcontractreadinessx.ImpactProducerState)(nil)).Elem(); got != want {
		t.Errorf("ImpactProducerState = %v, want identical to contract ImpactProducerState = %v", got, want)
	}
	if got, want := reflect.TypeOf((*ImpactProducerReadiness)(nil)).Elem(), reflect.TypeOf((*contractcontractreadinessx.ImpactProducerReadiness)(nil)).Elem(); got != want {
		t.Errorf("ImpactProducerReadiness = %v, want identical to contract ImpactProducerReadiness = %v", got, want)
	}
}
