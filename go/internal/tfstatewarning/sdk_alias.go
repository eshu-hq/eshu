// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatewarning

import sdktfstatewarning "github.com/eshu-hq/eshu-sdk/runtimecontract/tfstatewarning"

// Classification aliases sdktfstatewarning.Classification for core callers.
type Classification = sdktfstatewarning.Classification

// Constants aliasing sdktfstatewarning for core callers.
const (
	ActionabilityAcceptedGuardrail         = sdktfstatewarning.ActionabilityAcceptedGuardrail
	ActionabilityAcceptedNormalization     = sdktfstatewarning.ActionabilityAcceptedNormalization
	ActionabilityBlockingEvidence          = sdktfstatewarning.ActionabilityBlockingEvidence
	ActionabilityProviderSchemaSupport     = sdktfstatewarning.ActionabilityProviderSchemaSupport
	ActionabilitySourceNormalizationReview = sdktfstatewarning.ActionabilitySourceNormalizationReview
	ReasonProviderNotInSchemaBundle        = sdktfstatewarning.ReasonProviderNotInSchemaBundle
	ReasonResourceTypeNotInSchemaBundle    = sdktfstatewarning.ReasonResourceTypeNotInSchemaBundle
	SeverityBlocking                       = sdktfstatewarning.SeverityBlocking
	SeverityInfo                           = sdktfstatewarning.SeverityInfo
	SeverityWarning                        = sdktfstatewarning.SeverityWarning
	WarningKindProviderSchemaNotCovered    = sdktfstatewarning.WarningKindProviderSchemaNotCovered
)

// Variables and functions aliasing sdktfstatewarning for core callers.
var (
	Classify = sdktfstatewarning.Classify
)
