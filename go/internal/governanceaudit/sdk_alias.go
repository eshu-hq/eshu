// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package governanceaudit

import sdkgovernanceaudit "github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"

// ActorClass aliases sdkgovernanceaudit.ActorClass for core callers.
type ActorClass = sdkgovernanceaudit.ActorClass

// Count aliases sdkgovernanceaudit.Count for core callers.
type Count = sdkgovernanceaudit.Count

// Decision aliases sdkgovernanceaudit.Decision for core callers.
type Decision = sdkgovernanceaudit.Decision

// Event aliases sdkgovernanceaudit.Event for core callers.
type Event = sdkgovernanceaudit.Event

// EventType aliases sdkgovernanceaudit.EventType for core callers.
type EventType = sdkgovernanceaudit.EventType

// ScopeClass aliases sdkgovernanceaudit.ScopeClass for core callers.
type ScopeClass = sdkgovernanceaudit.ScopeClass

// Summary aliases sdkgovernanceaudit.Summary for core callers.
type Summary = sdkgovernanceaudit.Summary

// UnknownEnum aliases sdkgovernanceaudit.UnknownEnum for core callers.
type UnknownEnum = sdkgovernanceaudit.UnknownEnum

// Constants aliasing sdkgovernanceaudit for core callers.
const (
	ActorClassAnonymous             = sdkgovernanceaudit.ActorClassAnonymous
	ActorClassBrowserSession        = sdkgovernanceaudit.ActorClassBrowserSession
	ActorClassOperator              = sdkgovernanceaudit.ActorClassOperator
	ActorClassScopedToken           = sdkgovernanceaudit.ActorClassScopedToken
	ActorClassServicePrincipal      = sdkgovernanceaudit.ActorClassServicePrincipal
	ActorClassSharedToken           = sdkgovernanceaudit.ActorClassSharedToken
	ActorClassSystem                = sdkgovernanceaudit.ActorClassSystem
	DecisionAllowed                 = sdkgovernanceaudit.DecisionAllowed
	DecisionDenied                  = sdkgovernanceaudit.DecisionDenied
	DecisionUnavailable             = sdkgovernanceaudit.DecisionUnavailable
	EventTypeAPIMCPAuthentication   = sdkgovernanceaudit.EventTypeAPIMCPAuthentication
	EventTypeAdminRecoveryAction    = sdkgovernanceaudit.EventTypeAdminRecoveryAction
	EventTypeAdminRetirementAction  = sdkgovernanceaudit.EventTypeAdminRetirementAction
	EventTypeAskSearchRun           = sdkgovernanceaudit.EventTypeAskSearchRun
	EventTypeAuditRead              = sdkgovernanceaudit.EventTypeAuditRead
	EventTypeBootstrap              = sdkgovernanceaudit.EventTypeBootstrap
	EventTypeBreakGlass             = sdkgovernanceaudit.EventTypeBreakGlass
	EventTypeCollectorActivation    = sdkgovernanceaudit.EventTypeCollectorActivation
	EventTypeExport                 = sdkgovernanceaudit.EventTypeExport
	EventTypeExtensionActivation    = sdkgovernanceaudit.EventTypeExtensionActivation
	EventTypeIDPConfigChange        = sdkgovernanceaudit.EventTypeIDPConfigChange
	EventTypeIdentityAuthentication = sdkgovernanceaudit.EventTypeIdentityAuthentication
	EventTypeMFALifecycle           = sdkgovernanceaudit.EventTypeMFALifecycle
	EventTypeProviderBudgetDecision = sdkgovernanceaudit.EventTypeProviderBudgetDecision
	EventTypeReadAuthorization      = sdkgovernanceaudit.EventTypeReadAuthorization
	EventTypeRoleGrantChange        = sdkgovernanceaudit.EventTypeRoleGrantChange
	EventTypeSemanticPolicyDecision = sdkgovernanceaudit.EventTypeSemanticPolicyDecision
	EventTypeSensitiveDataAccess    = sdkgovernanceaudit.EventTypeSensitiveDataAccess
	EventTypeSessionLifecycle       = sdkgovernanceaudit.EventTypeSessionLifecycle
	EventTypeTenantSwitch           = sdkgovernanceaudit.EventTypeTenantSwitch
	EventTypeTokenLifecycle         = sdkgovernanceaudit.EventTypeTokenLifecycle
	ScopeClassAdmin                 = sdkgovernanceaudit.ScopeClassAdmin
	ScopeClassCollectorKind         = sdkgovernanceaudit.ScopeClassCollectorKind
	ScopeClassExtensionComponent    = sdkgovernanceaudit.ScopeClassExtensionComponent
	ScopeClassProviderProfile       = sdkgovernanceaudit.ScopeClassProviderProfile
	ScopeClassRepository            = sdkgovernanceaudit.ScopeClassRepository
	ScopeClassSourceClass           = sdkgovernanceaudit.ScopeClassSourceClass
	ScopeClassTenant                = sdkgovernanceaudit.ScopeClassTenant
	ScopeClassWorkspace             = sdkgovernanceaudit.ScopeClassWorkspace
)

// Variables and functions aliasing sdkgovernanceaudit for core callers.
var (
	Aggregate            = sdkgovernanceaudit.Aggregate
	NormalizeEvent       = sdkgovernanceaudit.NormalizeEvent
	NormalizeStoredEvent = sdkgovernanceaudit.NormalizeStoredEvent
	UnknownEnums         = sdkgovernanceaudit.UnknownEnums
)
