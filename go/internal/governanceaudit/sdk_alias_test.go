// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package governanceaudit

import (
	"testing"

	sdkgovernanceaudit "github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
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

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/governanceaudit",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit",
		Pins: map[string]sdklockstep.Pin{
			"ActorClassAnonymous":             {Local: ActorClassAnonymous, SDK: sdkgovernanceaudit.ActorClassAnonymous, Want: "anonymous"},
			"ActorClassBrowserSession":        {Local: ActorClassBrowserSession, SDK: sdkgovernanceaudit.ActorClassBrowserSession, Want: "browser_session"},
			"ActorClassOperator":              {Local: ActorClassOperator, SDK: sdkgovernanceaudit.ActorClassOperator, Want: "operator"},
			"ActorClassScopedToken":           {Local: ActorClassScopedToken, SDK: sdkgovernanceaudit.ActorClassScopedToken, Want: "scoped_token"},
			"ActorClassServicePrincipal":      {Local: ActorClassServicePrincipal, SDK: sdkgovernanceaudit.ActorClassServicePrincipal, Want: "service_principal"},
			"ActorClassSharedToken":           {Local: ActorClassSharedToken, SDK: sdkgovernanceaudit.ActorClassSharedToken, Want: "shared_token"},
			"ActorClassSystem":                {Local: ActorClassSystem, SDK: sdkgovernanceaudit.ActorClassSystem, Want: "system"},
			"DecisionAllowed":                 {Local: DecisionAllowed, SDK: sdkgovernanceaudit.DecisionAllowed, Want: "allowed"},
			"DecisionDenied":                  {Local: DecisionDenied, SDK: sdkgovernanceaudit.DecisionDenied, Want: "denied"},
			"DecisionUnavailable":             {Local: DecisionUnavailable, SDK: sdkgovernanceaudit.DecisionUnavailable, Want: "unavailable"},
			"EventTypeAPIMCPAuthentication":   {Local: EventTypeAPIMCPAuthentication, SDK: sdkgovernanceaudit.EventTypeAPIMCPAuthentication, Want: "api_mcp_authentication"},
			"EventTypeAdminRecoveryAction":    {Local: EventTypeAdminRecoveryAction, SDK: sdkgovernanceaudit.EventTypeAdminRecoveryAction, Want: "admin_recovery_action"},
			"EventTypeAdminRetirementAction":  {Local: EventTypeAdminRetirementAction, SDK: sdkgovernanceaudit.EventTypeAdminRetirementAction, Want: "admin_retirement_action"},
			"EventTypeAskSearchRun":           {Local: EventTypeAskSearchRun, SDK: sdkgovernanceaudit.EventTypeAskSearchRun, Want: "ask_search_run"},
			"EventTypeAuditRead":              {Local: EventTypeAuditRead, SDK: sdkgovernanceaudit.EventTypeAuditRead, Want: "audit_read"},
			"EventTypeBootstrap":              {Local: EventTypeBootstrap, SDK: sdkgovernanceaudit.EventTypeBootstrap, Want: "bootstrap"},
			"EventTypeBreakGlass":             {Local: EventTypeBreakGlass, SDK: sdkgovernanceaudit.EventTypeBreakGlass, Want: "break_glass"},
			"EventTypeCollectorActivation":    {Local: EventTypeCollectorActivation, SDK: sdkgovernanceaudit.EventTypeCollectorActivation, Want: "collector_activation"},
			"EventTypeExport":                 {Local: EventTypeExport, SDK: sdkgovernanceaudit.EventTypeExport, Want: "export"},
			"EventTypeExtensionActivation":    {Local: EventTypeExtensionActivation, SDK: sdkgovernanceaudit.EventTypeExtensionActivation, Want: "extension_activation"},
			"EventTypeIDPConfigChange":        {Local: EventTypeIDPConfigChange, SDK: sdkgovernanceaudit.EventTypeIDPConfigChange, Want: "idp_config_change"},
			"EventTypeIdentityAuthentication": {Local: EventTypeIdentityAuthentication, SDK: sdkgovernanceaudit.EventTypeIdentityAuthentication, Want: "identity_authentication"},
			"EventTypeMFALifecycle":           {Local: EventTypeMFALifecycle, SDK: sdkgovernanceaudit.EventTypeMFALifecycle, Want: "mfa_lifecycle"},
			"EventTypeProviderBudgetDecision": {Local: EventTypeProviderBudgetDecision, SDK: sdkgovernanceaudit.EventTypeProviderBudgetDecision, Want: "provider_budget_decision"},
			"EventTypeReadAuthorization":      {Local: EventTypeReadAuthorization, SDK: sdkgovernanceaudit.EventTypeReadAuthorization, Want: "read_authorization"},
			"EventTypeRoleGrantChange":        {Local: EventTypeRoleGrantChange, SDK: sdkgovernanceaudit.EventTypeRoleGrantChange, Want: "role_grant_change"},
			"EventTypeSemanticPolicyDecision": {Local: EventTypeSemanticPolicyDecision, SDK: sdkgovernanceaudit.EventTypeSemanticPolicyDecision, Want: "semantic_policy_decision"},
			"EventTypeSensitiveDataAccess":    {Local: EventTypeSensitiveDataAccess, SDK: sdkgovernanceaudit.EventTypeSensitiveDataAccess, Want: "sensitive_data_access"},
			"EventTypeSessionLifecycle":       {Local: EventTypeSessionLifecycle, SDK: sdkgovernanceaudit.EventTypeSessionLifecycle, Want: "session_lifecycle"},
			"EventTypeTenantSwitch":           {Local: EventTypeTenantSwitch, SDK: sdkgovernanceaudit.EventTypeTenantSwitch, Want: "tenant_switch"},
			"EventTypeTokenLifecycle":         {Local: EventTypeTokenLifecycle, SDK: sdkgovernanceaudit.EventTypeTokenLifecycle, Want: "token_lifecycle"},
			"ScopeClassAdmin":                 {Local: ScopeClassAdmin, SDK: sdkgovernanceaudit.ScopeClassAdmin, Want: "admin"},
			"ScopeClassCollectorKind":         {Local: ScopeClassCollectorKind, SDK: sdkgovernanceaudit.ScopeClassCollectorKind, Want: "collector_kind"},
			"ScopeClassExtensionComponent":    {Local: ScopeClassExtensionComponent, SDK: sdkgovernanceaudit.ScopeClassExtensionComponent, Want: "extension_component"},
			"ScopeClassProviderProfile":       {Local: ScopeClassProviderProfile, SDK: sdkgovernanceaudit.ScopeClassProviderProfile, Want: "provider_profile"},
			"ScopeClassRepository":            {Local: ScopeClassRepository, SDK: sdkgovernanceaudit.ScopeClassRepository, Want: "repository"},
			"ScopeClassSourceClass":           {Local: ScopeClassSourceClass, SDK: sdkgovernanceaudit.ScopeClassSourceClass, Want: "source_class"},
			"ScopeClassTenant":                {Local: ScopeClassTenant, SDK: sdkgovernanceaudit.ScopeClassTenant, Want: "tenant"},
			"ScopeClassWorkspace":             {Local: ScopeClassWorkspace, SDK: sdkgovernanceaudit.ScopeClassWorkspace, Want: "workspace"},
		},
	})

	ev := Event{Type: EventType("future_event")}
	got := UnknownEnums(ev)
	want := sdkgovernanceaudit.UnknownEnums(ev)
	if len(got) != len(want) || len(got) == 0 || got[0] != want[0] {
		t.Fatalf("UnknownEnums() = %v, want %v", got, want)
	}
}
