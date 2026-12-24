// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import sdktelemetrycontract "github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"

// TraceHandler aliases sdktelemetrycontract.TraceHandler for core callers.
type TraceHandler = sdktelemetrycontract.TraceHandler

// Constants aliasing sdktelemetrycontract for core callers.
const (
	LogKeyCICDActionsExhausted          = sdktelemetrycontract.LogKeyCICDActionsExhausted
	LogKeyCICDActionsRequeued           = sdktelemetrycontract.LogKeyCICDActionsRequeued
	LogKeyFencingToken                  = sdktelemetrycontract.LogKeyFencingToken
	LogKeyFileGroupAttempt              = sdktelemetrycontract.LogKeyFileGroupAttempt
	LogKeyFileGroupAttempts             = sdktelemetrycontract.LogKeyFileGroupAttempts
	LogKeyFileGroupCallID               = sdktelemetrycontract.LogKeyFileGroupCallID
	LogKeyFileGroupConsumeDuration      = sdktelemetrycontract.LogKeyFileGroupConsumeDuration
	LogKeyFileGroupDuration             = sdktelemetrycontract.LogKeyFileGroupDuration
	LogKeyFileGroupOutcome              = sdktelemetrycontract.LogKeyFileGroupOutcome
	LogKeyFileGroupPostCallbackDuration = sdktelemetrycontract.LogKeyFileGroupPostCallbackDuration
	LogKeyFileGroupRowCount             = sdktelemetrycontract.LogKeyFileGroupRowCount
	LogKeyFileGroupRunDuration          = sdktelemetrycontract.LogKeyFileGroupRunDuration
	LogKeyFileGroupStatementCount       = sdktelemetrycontract.LogKeyFileGroupStatementCount
	LogKeyFileGroupStatementIndex       = sdktelemetrycontract.LogKeyFileGroupStatementIndex
	LogKeyFileGroupTemplateID           = sdktelemetrycontract.LogKeyFileGroupTemplateID
	LogKeyRefreshSkipReason             = sdktelemetrycontract.LogKeyRefreshSkipReason
	LogKeySkipRetract                   = sdktelemetrycontract.LogKeySkipRetract
	LogKeySkipRetractReason             = sdktelemetrycontract.LogKeySkipRetractReason
	PhaseDiscovery                      = sdktelemetrycontract.PhaseDiscovery
	PhaseEmission                       = sdktelemetrycontract.PhaseEmission
	PhaseParsing                        = sdktelemetrycontract.PhaseParsing
	PhaseProjection                     = sdktelemetrycontract.PhaseProjection
	PhaseQuery                          = sdktelemetrycontract.PhaseQuery
	PhaseReduction                      = sdktelemetrycontract.PhaseReduction
	PhaseServe                          = sdktelemetrycontract.PhaseServe
	PhaseShared                         = sdktelemetrycontract.PhaseShared
)

// Variables and functions aliasing sdktelemetrycontract for core callers.
var (
	AcceptanceAttrs             = sdktelemetrycontract.AcceptanceAttrs
	AcceptanceStaleCountAttr    = sdktelemetrycontract.AcceptanceStaleCountAttr
	DomainAttrs                 = sdktelemetrycontract.DomainAttrs
	EventAttr                   = sdktelemetrycontract.EventAttr
	FailureClassAttr            = sdktelemetrycontract.FailureClassAttr
	LogDroppedLeaseRenewalError = sdktelemetrycontract.LogDroppedLeaseRenewalError
	NewLogger                   = sdktelemetrycontract.NewLogger
	NewLoggerWithWriter         = sdktelemetrycontract.NewLoggerWithWriter
	PhaseAttr                   = sdktelemetrycontract.PhaseAttr
	ScopeAttrs                  = sdktelemetrycontract.ScopeAttrs
)
