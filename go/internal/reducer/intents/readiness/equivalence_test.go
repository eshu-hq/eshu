// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readiness

import (
	"reflect"
	"testing"

	contractcontractphasex "github.com/eshu-hq/eshu/go/internal/contract/phase"
)

var (
	_ = StateForIntentValue
	_ = PublishIntentGraphPhase
	_ = PublishIntentGraphPhaseWithRepair
	_ = PublishPhaseStatesWithRepair
	_ = APIEndpointRepoPathPresenceKey
	_ = HandlesRouteEndpointPresenceKey
	_ = RepoWorkloadPresenceKey
	_ = RunsInRepoWorkloadPresenceKey
	_ = WorkloadMaterializationRepoReadinessKey
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "Keyspace", want: reflect.TypeOf((*Keyspace)(nil)).Elem()},
		{name: "Phase", want: reflect.TypeOf((*Phase)(nil)).Elem()},
		{name: "PhaseKey", want: reflect.TypeOf((*PhaseKey)(nil)).Elem()},
		{name: "PhaseState", want: reflect.TypeOf((*PhaseState)(nil)).Elem()},
		{name: "PhasePublisher", want: reflect.TypeOf((*PhasePublisher)(nil)).Elem()},
		{name: "PhaseRepair", want: reflect.TypeOf((*PhaseRepair)(nil)).Elem()},
		{name: "PhaseRepairQueue", want: reflect.TypeOf((*PhaseRepairQueue)(nil)).Elem()},
		{name: "IntentAnchor", want: reflect.TypeOf((*IntentAnchor)(nil)).Elem()},
		{name: "EndpointPresenceRow", want: reflect.TypeOf((*EndpointPresenceRow)(nil)).Elem()},
		{name: "EndpointPresenceWriter", want: reflect.TypeOf((*EndpointPresenceWriter)(nil)).Elem()},
		{name: "EndpointPresenceLookup", want: reflect.TypeOf((*EndpointPresenceLookup)(nil)).Elem()},
		{name: "ReadinessLookup", want: reflect.TypeOf((*ReadinessLookup)(nil)).Elem()},
		{name: "ReadinessPrefetch", want: reflect.TypeOf((*ReadinessPrefetch)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		KeyspaceCodeEntitiesUID,
		KeyspaceServiceUID,
		KeyspaceDeployableUnitUID,
		KeyspaceTerraformResourceUID,
		KeyspaceTerraformModuleUID,
		KeyspaceCloudResourceUID,
		KeyspaceKubernetesWorkloadUID,
		KeyspaceSecurityGroupEndpointUID,
		KeyspaceSecurityGroupRuleUID,
		KeyspaceWebhookEventUID,
		KeyspaceCrossRepoEvidence,
		KeyspaceAPIEndpointRepoPath,
		KeyspaceRepoWorkloadPresence,
		PhaseCanonicalNodesCommitted,
		PhaseDeployableUnitCorrelation,
		PhaseSemanticNodesCommitted,
		PhaseBackwardEvidenceCommitted,
		PhaseDeploymentMapping,
		PhaseWorkloadMaterialization,
		PhaseCrossSourceAnchorReady,
		AcceptanceUnitID,
		KeyFromScope,
		PublishEndpointPresence,
		PhaseRepairsFromStates,
		StateForIntent,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestContractAliasTypeEquivalence(t *testing.T) {
	if got, want := reflect.TypeOf((*Keyspace)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.Keyspace)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Keyspace = %v, want identical to contract Keyspace = %v", got, want)
	}
	if got, want := reflect.TypeOf((*Phase)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.Phase)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("Phase = %v, want identical to contract Phase = %v", got, want)
	}
	if got, want := reflect.TypeOf((*PhaseKey)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.PhaseKey)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("PhaseKey = %v, want identical to contract PhaseKey = %v", got, want)
	}
	if got, want := reflect.TypeOf((*PhaseState)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.PhaseState)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("PhaseState = %v, want identical to contract PhaseState = %v", got, want)
	}
	if got, want := reflect.TypeOf((*PhasePublisher)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.PhasePublisher)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("PhasePublisher = %v, want identical to contract PhasePublisher = %v", got, want)
	}
	if got, want := reflect.TypeOf((*PhaseRepair)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.PhaseRepair)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("PhaseRepair = %v, want identical to contract PhaseRepair = %v", got, want)
	}
	if got, want := reflect.TypeOf((*PhaseRepairQueue)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.PhaseRepairQueue)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("PhaseRepairQueue = %v, want identical to contract PhaseRepairQueue = %v", got, want)
	}
	if got, want := reflect.TypeOf((*IntentAnchor)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.IntentAnchor)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("IntentAnchor = %v, want identical to contract IntentAnchor = %v", got, want)
	}
	if got, want := reflect.TypeOf((*EndpointPresenceRow)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.EndpointPresenceRow)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("EndpointPresenceRow = %v, want identical to contract EndpointPresenceRow = %v", got, want)
	}
	if got, want := reflect.TypeOf((*EndpointPresenceWriter)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.EndpointPresenceWriter)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("EndpointPresenceWriter = %v, want identical to contract EndpointPresenceWriter = %v", got, want)
	}
	if got, want := reflect.TypeOf((*EndpointPresenceLookup)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.EndpointPresenceLookup)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("EndpointPresenceLookup = %v, want identical to contract EndpointPresenceLookup = %v", got, want)
	}
	if got, want := reflect.TypeOf((*ReadinessLookup)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.ReadinessLookup)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("ReadinessLookup = %v, want identical to contract ReadinessLookup = %v", got, want)
	}
	if got, want := reflect.TypeOf((*ReadinessPrefetch)(nil)).Elem(), reflect.TypeOf((*contractcontractphasex.ReadinessPrefetch)(nil)).Elem(); !sameValue(got, want) {
		t.Errorf("ReadinessPrefetch = %v, want identical to contract ReadinessPrefetch = %v", got, want)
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
	if got, want := any(AcceptanceUnitID), any(contractcontractphasex.AcceptanceUnitID); !sameValue(got, want) {
		t.Errorf("AcceptanceUnitID = %v, want identical to contract AcceptanceUnitID = %v", got, want)
	}
	if got, want := any(KeyFromScope), any(contractcontractphasex.KeyFromScope); !sameValue(got, want) {
		t.Errorf("KeyFromScope = %v, want identical to contract KeyFromScope = %v", got, want)
	}
	if got, want := any(PublishEndpointPresence), any(contractcontractphasex.PublishEndpointPresence); !sameValue(got, want) {
		t.Errorf("PublishEndpointPresence = %v, want identical to contract PublishEndpointPresence = %v", got, want)
	}
	if got, want := any(PhaseRepairsFromStates), any(contractcontractphasex.PhaseRepairsFromStates); !sameValue(got, want) {
		t.Errorf("PhaseRepairsFromStates = %v, want identical to contract PhaseRepairsFromStates = %v", got, want)
	}
	if got, want := any(StateForIntent), any(contractcontractphasex.StateForIntent); !sameValue(got, want) {
		t.Errorf("StateForIntent = %v, want identical to contract StateForIntent = %v", got, want)
	}
	if got, want := any(KeyspaceSecurityGroupEndpointUID), any(contractcontractphasex.KeyspaceSecurityGroupEndpointUID); !sameValue(got, want) {
		t.Errorf("KeyspaceSecurityGroupEndpointUID = %v, want identical to contract KeyspaceSecurityGroupEndpointUID = %v", got, want)
	}
	if got, want := any(PhaseDeployableUnitCorrelation), any(contractcontractphasex.PhaseDeployableUnitCorrelation); !sameValue(got, want) {
		t.Errorf("PhaseDeployableUnitCorrelation = %v, want identical to contract PhaseDeployableUnitCorrelation = %v", got, want)
	}
	if got, want := any(PhaseBackwardEvidenceCommitted), any(contractcontractphasex.PhaseBackwardEvidenceCommitted); !sameValue(got, want) {
		t.Errorf("PhaseBackwardEvidenceCommitted = %v, want identical to contract PhaseBackwardEvidenceCommitted = %v", got, want)
	}
}
