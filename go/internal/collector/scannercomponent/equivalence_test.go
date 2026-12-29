// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannercomponent

import (
	"reflect"
	"testing"

	contractcontractscannerx "github.com/eshu-hq/eshu/go/internal/contract/scanner"
)

var (
	_ = AnalyzerFor
	_ = ManifestFor
	_ = RequiredGrantsFor
	_ = RequiredGrants
	_ = VerifySeededArtifact
	_ = SatelliteSeedPins
	_ = VerifySatelliteSeededArtifact
	_ = AnalyzerLane
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "GoModuleRepository", want: reflect.TypeOf((*GoModuleRepository)(nil)).Elem()},
		{name: "GoModuleRepositoryFilter", want: reflect.TypeOf((*GoModuleRepositoryFilter)(nil)).Elem()},
		{name: "GoModuleRepositoryPage", want: reflect.TypeOf((*GoModuleRepositoryPage)(nil)).Elem()},
		{name: "GoReachabilityTarget", want: reflect.TypeOf((*GoReachabilityTarget)(nil)).Elem()},
		{name: "RequestedScopeSet", want: reflect.TypeOf((*RequestedScopeSet)(nil)).Elem()},
		{name: "StaleEvidenceFence", want: reflect.TypeOf((*StaleEvidenceFence)(nil)).Elem()},
		{name: "StaleEvidenceFenceResult", want: reflect.TypeOf((*StaleEvidenceFenceResult)(nil)).Elem()},
		{name: "TargetKind", want: reflect.TypeOf((*TargetKind)(nil)).Elem()},
		{name: "AnalyzerKind", want: reflect.TypeOf((*AnalyzerKind)(nil)).Elem()},
		{name: "ExecutionLane", want: reflect.TypeOf((*ExecutionLane)(nil)).Elem()},
		{name: "FailureDisposition", want: reflect.TypeOf((*FailureDisposition)(nil)).Elem()},
		{name: "FailureClass", want: reflect.TypeOf((*FailureClass)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		GoReachabilityScopePrefix,
		InstallationOwnerKeyPrefix,
		GoModulePageSize,
		EcosystemGo,
		TargetRepository,
		TargetImage,
		TargetArtifact,
		IDImage,
		IDSBOM,
		IDOSRuntime,
		IDGoReachability,
		Version,
		CollectorSDKProtocolV1Alpha3,
		SatelliteDocumentImportID,
		SatelliteMediaImportID,
		AnalyzerSBOMGeneration,
		AnalyzerImageUnpacking,
		AnalyzerSourceAnalysis,
		AnalyzerOSPackageExtraction,
		AnalyzerGoReachability,
		AnalyzerSecretScan,
		AnalyzerLicenseScan,
		AnalyzerMisconfigurationScan,
		AnalyzerVulnerabilityMatching,
		AnalyzerCoverageReadiness,
		AnalyzerSecurityPriority,
		LaneScannerWorker,
		LaneReducer,
		FailureRetryable,
		FailureDeadLetter,
		FailureClassAnalyzerFailed,
		FailureClassCPULimitExceeded,
		FailureClassMemoryLimitExceeded,
		FailureClassTimeout,
		FailureClassInputLimitExceeded,
		FailureClassFileLimitExceeded,
		FailureClassFactLimitExceeded,
		FailureClassTargetUnavailable,
		FailureClassUnsupportedTarget,
		FailureClassSourceUnavailable,
		FailureClassCommitFailed,
		GoModulePageWindow,
		GoReachabilityScopeID,
		ParseGoReachabilityScopeID,
		ResolveGoReachabilityTarget,
		ValidCloneURL,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*GoModuleRepository)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.GoModuleRepository)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("GoModuleRepository = %v, want identical to contract GoModuleRepository = %v", got, want)
	}
	if got, want := reflect.TypeOf((*GoModuleRepositoryFilter)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.GoModuleRepositoryFilter)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("GoModuleRepositoryFilter = %v, want identical to contract GoModuleRepositoryFilter = %v", got, want)
	}
	if got, want := reflect.TypeOf((*GoModuleRepositoryPage)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.GoModuleRepositoryPage)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("GoModuleRepositoryPage = %v, want identical to contract GoModuleRepositoryPage = %v", got, want)
	}
	if got, want := reflect.TypeOf((*GoReachabilityTarget)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.GoReachabilityTarget)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("GoReachabilityTarget = %v, want identical to contract GoReachabilityTarget = %v", got, want)
	}
	if got, want := reflect.TypeOf((*RequestedScopeSet)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.RequestedScopeSet)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("RequestedScopeSet = %v, want identical to contract RequestedScopeSet = %v", got, want)
	}
	if got, want := reflect.TypeOf((*StaleEvidenceFence)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.StaleEvidenceFence)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("StaleEvidenceFence = %v, want identical to contract StaleEvidenceFence = %v", got, want)
	}
	if got, want := reflect.TypeOf((*StaleEvidenceFenceResult)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.StaleEvidenceFenceResult)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("StaleEvidenceFenceResult = %v, want identical to contract StaleEvidenceFenceResult = %v", got, want)
	}
	if got, want := reflect.TypeOf((*TargetKind)(nil)).Elem(), reflect.TypeOf((*contractcontractscannerx.TargetKind)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("TargetKind = %v, want identical to contract TargetKind = %v", got, want)
	}
}

func sameValue(got, want any) bool {
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	if gv.Kind() == reflect.Func || wv.Kind() == reflect.Func {
		return gv.Kind() == wv.Kind() && gv.Pointer() == wv.Pointer()
	}
	return reflect.DeepEqual(got, want)
}

func TestContractAliasValueEquivalence(t *testing.T) {
	if got, want := any(GoModulePageWindow), any(contractcontractscannerx.GoModulePageWindow); !sameValue(got, want) {
		t.Errorf("GoModulePageWindow = %v, want identical to contract GoModulePageWindow = %v", got, want)
	}
	if got, want := any(GoReachabilityScopeID), any(contractcontractscannerx.GoReachabilityScopeID); !sameValue(got, want) {
		t.Errorf("GoReachabilityScopeID = %v, want identical to contract GoReachabilityScopeID = %v", got, want)
	}
	if got, want := any(ParseGoReachabilityScopeID), any(contractcontractscannerx.ParseGoReachabilityScopeID); !sameValue(got, want) {
		t.Errorf("ParseGoReachabilityScopeID = %v, want identical to contract ParseGoReachabilityScopeID = %v", got, want)
	}
	if got, want := any(ResolveGoReachabilityTarget), any(contractcontractscannerx.ResolveGoReachabilityTarget); !sameValue(got, want) {
		t.Errorf("ResolveGoReachabilityTarget = %v, want identical to contract ResolveGoReachabilityTarget = %v", got, want)
	}
	if got, want := any(ValidCloneURL), any(contractcontractscannerx.ValidCloneURL); !sameValue(got, want) {
		t.Errorf("ValidCloneURL = %v, want identical to contract ValidCloneURL = %v", got, want)
	}
	if got, want := any(InstallationOwnerKeyPrefix), any(contractcontractscannerx.InstallationOwnerKeyPrefix); !sameValue(got, want) {
		t.Errorf("InstallationOwnerKeyPrefix = %v, want identical to contract InstallationOwnerKeyPrefix = %v", got, want)
	}
}
