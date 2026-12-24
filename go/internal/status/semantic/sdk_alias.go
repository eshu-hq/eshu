// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import sdksemantic "github.com/eshu-hq/eshu-sdk/runtimecontract/status/semantic"

// ExtractionAuditSnapshot aliases sdksemantic.ExtractionAuditSnapshot for core callers.
type ExtractionAuditSnapshot = sdksemantic.ExtractionAuditSnapshot

// ExtractionBudgetDecisionCount aliases sdksemantic.ExtractionBudgetDecisionCount for core callers.
type ExtractionBudgetDecisionCount = sdksemantic.ExtractionBudgetDecisionCount

// ExtractionBudgetSnapshot aliases sdksemantic.ExtractionBudgetSnapshot for core callers.
type ExtractionBudgetSnapshot = sdksemantic.ExtractionBudgetSnapshot

// ExtractionDecisionCount aliases sdksemantic.ExtractionDecisionCount for core callers.
type ExtractionDecisionCount = sdksemantic.ExtractionDecisionCount

// ExtractionJSON aliases sdksemantic.ExtractionJSON for core callers.
type ExtractionJSON = sdksemantic.ExtractionJSON

// ExtractionProviderProfileQueueCount aliases sdksemantic.ExtractionProviderProfileQueueCount for core callers.
type ExtractionProviderProfileQueueCount = sdksemantic.ExtractionProviderProfileQueueCount

// ExtractionQueueSnapshot aliases sdksemantic.ExtractionQueueSnapshot for core callers.
type ExtractionQueueSnapshot = sdksemantic.ExtractionQueueSnapshot

// ExtractionStatus aliases sdksemantic.ExtractionStatus for core callers.
type ExtractionStatus = sdksemantic.ExtractionStatus

// ProviderProfileJSON aliases sdksemantic.ProviderProfileJSON for core callers.
type ProviderProfileJSON = sdksemantic.ProviderProfileJSON

// ProviderProfileStatus aliases sdksemantic.ProviderProfileStatus for core callers.
type ProviderProfileStatus = sdksemantic.ProviderProfileStatus

// Constants aliasing sdksemantic for core callers.
const (
	ExtractionAvailable                    = sdksemantic.ExtractionAvailable
	ExtractionAvailableButDisabledForScope = sdksemantic.ExtractionAvailableButDisabledForScope
	ExtractionDisabledByPolicy             = sdksemantic.ExtractionDisabledByPolicy
	ExtractionProviderUnhealthy            = sdksemantic.ExtractionProviderUnhealthy
	ExtractionReasonInvalidState           = sdksemantic.ExtractionReasonInvalidState
	ExtractionReasonPolicyDisabled         = sdksemantic.ExtractionReasonPolicyDisabled
	ExtractionReasonProviderConfigured     = sdksemantic.ExtractionReasonProviderConfigured
	ExtractionReasonProviderNotConfigured  = sdksemantic.ExtractionReasonProviderNotConfigured
	ExtractionReasonProviderUnhealthy      = sdksemantic.ExtractionReasonProviderUnhealthy
	ExtractionReasonScopeDisabled          = sdksemantic.ExtractionReasonScopeDisabled
	ExtractionUnavailable                  = sdksemantic.ExtractionUnavailable
	ProviderProfileConfigured              = sdksemantic.ProviderProfileConfigured
	ProviderProfileHealthy                 = sdksemantic.ProviderProfileHealthy
	ProviderProfileUnconfigured            = sdksemantic.ProviderProfileUnconfigured
	ProviderProfileUnhealthy               = sdksemantic.ProviderProfileUnhealthy
)

// Variables and functions aliasing sdksemantic for core callers.
var (
	CloneProviderProfiles          = sdksemantic.CloneProviderProfiles
	DefaultExtractionStatus        = sdksemantic.DefaultExtractionStatus
	ExtractionStatusJSON           = sdksemantic.ExtractionStatusJSON
	ExtractionSupportedStates      = sdksemantic.ExtractionSupportedStates
	NormalizeExtractionStatus      = sdksemantic.NormalizeExtractionStatus
	ProviderProfileSupportedStates = sdksemantic.ProviderProfileSupportedStates
	ProviderProfilesJSON           = sdksemantic.ProviderProfilesJSON
	RenderExtractionLine           = sdksemantic.RenderExtractionLine
)
