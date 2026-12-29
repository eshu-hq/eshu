// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package phase

import (
	"reflect"
	"testing"
)

var (
	_ = AcceptanceUnitID
	_ = PublishEndpointPresence
	_ = KeyFromScope
	_ = StateForIntent
	_ = PhaseRepairsFromStates
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "EndpointPresenceRow", want: reflect.TypeOf((*EndpointPresenceRow)(nil)).Elem()},
		{name: "EndpointPresenceWriter", want: reflect.TypeOf((*EndpointPresenceWriter)(nil)).Elem()},
		{name: "Keyspace", want: reflect.TypeOf((*Keyspace)(nil)).Elem()},
		{name: "Phase", want: reflect.TypeOf((*Phase)(nil)).Elem()},
		{name: "PhaseKey", want: reflect.TypeOf((*PhaseKey)(nil)).Elem()},
		{name: "ReadinessLookup", want: reflect.TypeOf((*ReadinessLookup)(nil)).Elem()},
		{name: "ReadinessPrefetch", want: reflect.TypeOf((*ReadinessPrefetch)(nil)).Elem()},
		{name: "PhaseState", want: reflect.TypeOf((*PhaseState)(nil)).Elem()},
		{name: "PhasePublisher", want: reflect.TypeOf((*PhasePublisher)(nil)).Elem()},
		{name: "IntentAnchor", want: reflect.TypeOf((*IntentAnchor)(nil)).Elem()},
		{name: "EndpointPresenceLookup", want: reflect.TypeOf((*EndpointPresenceLookup)(nil)).Elem()},
		{name: "PhaseRepair", want: reflect.TypeOf((*PhaseRepair)(nil)).Elem()},
		{name: "PhaseRepairQueue", want: reflect.TypeOf((*PhaseRepairQueue)(nil)).Elem()},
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
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestAcceptanceUnitIDAndKeyFromScope(t *testing.T) {
	if got := AcceptanceUnitID(" scope ", []string{"", " unit "}); got != "unit" {
		t.Fatalf("AcceptanceUnitID with entity keys = %q, want unit", got)
	}
	if got := AcceptanceUnitID(" scope ", nil); got != "scope" {
		t.Fatalf("AcceptanceUnitID fallback = %q, want scope", got)
	}
	key, ok := KeyFromScope("scope", "gen", []string{"unit"}, KeyspaceServiceUID)
	if !ok || key.AcceptanceUnitID != "unit" || key.GenerationID != "gen" || key.Keyspace != KeyspaceServiceUID {
		t.Fatalf("KeyFromScope = %+v, %v; want unit/gen/service_uid key", key, ok)
	}
	if _, ok := KeyFromScope("", "gen", nil, KeyspaceServiceUID); ok {
		t.Fatal("blank scope must not build a phase key")
	}
	if _, ok := KeyFromScope("scope", "", nil, KeyspaceServiceUID); ok {
		t.Fatal("blank generation must not build a phase key")
	}
}
