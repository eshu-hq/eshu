// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package governanceaudit

import (
	"testing"

	sdkgovernanceaudit "github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
)

var (
	_ *ActorClass  = (*sdkgovernanceaudit.ActorClass)(nil)
	_ *Count       = (*sdkgovernanceaudit.Count)(nil)
	_ *Decision    = (*sdkgovernanceaudit.Decision)(nil)
	_ *Event       = (*sdkgovernanceaudit.Event)(nil)
	_ *EventType   = (*sdkgovernanceaudit.EventType)(nil)
	_ *ScopeClass  = (*sdkgovernanceaudit.ScopeClass)(nil)
	_ *Summary     = (*sdkgovernanceaudit.Summary)(nil)
	_ *UnknownEnum = (*sdkgovernanceaudit.UnknownEnum)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic wire enum literals from base commit 93fdea6fba alongside
	// SDK alias-identity checks.
	decisions := []struct {
		name string
		got  Decision
		sdk  sdkgovernanceaudit.Decision
		want Decision
	}{
		{"DecisionAllowed", DecisionAllowed, sdkgovernanceaudit.DecisionAllowed, "allowed"},
		{"DecisionDenied", DecisionDenied, sdkgovernanceaudit.DecisionDenied, "denied"},
		{"DecisionUnavailable", DecisionUnavailable, sdkgovernanceaudit.DecisionUnavailable, "unavailable"},
	}
	for _, tc := range decisions {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	actors := []struct {
		name string
		got  ActorClass
		sdk  sdkgovernanceaudit.ActorClass
		want ActorClass
	}{
		{"ActorClassAnonymous", ActorClassAnonymous, sdkgovernanceaudit.ActorClassAnonymous, "anonymous"},
		{"ActorClassScopedToken", ActorClassScopedToken, sdkgovernanceaudit.ActorClassScopedToken, "scoped_token"},
		{"ActorClassOperator", ActorClassOperator, sdkgovernanceaudit.ActorClassOperator, "operator"},
		{"ActorClassSystem", ActorClassSystem, sdkgovernanceaudit.ActorClassSystem, "system"},
	}
	for _, tc := range actors {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	scopes := []struct {
		name string
		got  ScopeClass
		sdk  sdkgovernanceaudit.ScopeClass
		want ScopeClass
	}{
		{"ScopeClassTenant", ScopeClassTenant, sdkgovernanceaudit.ScopeClassTenant, "tenant"},
		{"ScopeClassRepository", ScopeClassRepository, sdkgovernanceaudit.ScopeClassRepository, "repository"},
		{"ScopeClassAdmin", ScopeClassAdmin, sdkgovernanceaudit.ScopeClassAdmin, "admin"},
	}
	for _, tc := range scopes {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	events := []struct {
		name string
		got  EventType
		sdk  sdkgovernanceaudit.EventType
		want EventType
	}{
		{"EventTypeReadAuthorization", EventTypeReadAuthorization, sdkgovernanceaudit.EventTypeReadAuthorization, "read_authorization"},
		{"EventTypeAdminRecoveryAction", EventTypeAdminRecoveryAction, sdkgovernanceaudit.EventTypeAdminRecoveryAction, "admin_recovery_action"},
		{"EventTypeAdminRetirementAction", EventTypeAdminRetirementAction, sdkgovernanceaudit.EventTypeAdminRetirementAction, "admin_retirement_action"},
	}
	for _, tc := range events {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	ev := Event{Type: EventType("future_event")}
	got := UnknownEnums(ev)
	want := sdkgovernanceaudit.UnknownEnums(ev)
	if len(got) != len(want) || len(got) == 0 || got[0] != want[0] {
		t.Fatalf("UnknownEnums() = %v, want %v", got, want)
	}
}
