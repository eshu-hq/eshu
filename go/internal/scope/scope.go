// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import sdkscope "github.com/eshu-hq/eshu-sdk/runtimecontract/scope"

// ActiveReprojection aliases sdkscope.ActiveReprojection for core callers.
type ActiveReprojection = sdkscope.ActiveReprojection

// DeltaSyncBaseline aliases sdkscope.DeltaSyncBaseline for core callers.
type DeltaSyncBaseline = sdkscope.DeltaSyncBaseline

// FullReconcileState aliases sdkscope.FullReconcileState for core callers.
type FullReconcileState = sdkscope.FullReconcileState

// GenerationStatus aliases sdkscope.GenerationStatus for core callers.
type GenerationStatus = sdkscope.GenerationStatus

// IngestionScope aliases sdkscope.IngestionScope for core callers.
type IngestionScope = sdkscope.IngestionScope

// ScopeGeneration aliases sdkscope.ScopeGeneration for core callers.
type ScopeGeneration = sdkscope.ScopeGeneration

// ScopeKind aliases sdkscope.ScopeKind for core callers.
type ScopeKind = sdkscope.ScopeKind

// SecurityAlertTargetSet aliases sdkscope.SecurityAlertTargetSet for core callers.
type SecurityAlertTargetSet = sdkscope.SecurityAlertTargetSet

// StreamDroppedPaths aliases sdkscope.StreamDroppedPaths for core callers.
type StreamDroppedPaths = sdkscope.StreamDroppedPaths

// TriggerKind aliases sdkscope.TriggerKind for core callers.
type TriggerKind = sdkscope.TriggerKind

// UncoveredProjectionWriter aliases sdkscope.UncoveredProjectionWriter for core callers.
type UncoveredProjectionWriter = sdkscope.UncoveredProjectionWriter

// Constants aliasing sdkscope for core callers.
const (
	GenerationStatusActive                    = sdkscope.GenerationStatusActive
	GenerationStatusCompleted                 = sdkscope.GenerationStatusCompleted
	GenerationStatusFailed                    = sdkscope.GenerationStatusFailed
	GenerationStatusPending                   = sdkscope.GenerationStatusPending
	GenerationStatusSuperseded                = sdkscope.GenerationStatusSuperseded
	GitRepositoryScopePrefix                  = sdkscope.GitRepositoryScopePrefix
	KindAccount                               = sdkscope.KindAccount
	KindCICDRun                               = sdkscope.KindCICDRun
	KindCluster                               = sdkscope.KindCluster
	KindContainerRegistryRepository           = sdkscope.KindContainerRegistryRepository
	KindDocumentationSource                   = sdkscope.KindDocumentationSource
	KindEventTrigger                          = sdkscope.KindEventTrigger
	KindJiraSite                              = sdkscope.KindJiraSite
	KindPackageRegistry                       = sdkscope.KindPackageRegistry
	KindPagerDutyAccount                      = sdkscope.KindPagerDutyAccount
	KindRegion                                = sdkscope.KindRegion
	KindRepository                            = sdkscope.KindRepository
	KindRepositoryRef                         = sdkscope.KindRepositoryRef
	KindSBOMAttestation                       = sdkscope.KindSBOMAttestation
	KindScannerWorker                         = sdkscope.KindScannerWorker
	KindSecurityAlert                         = sdkscope.KindSecurityAlert
	KindStateSnapshot                         = sdkscope.KindStateSnapshot
	KindVaultCluster                          = sdkscope.KindVaultCluster
	KindVulnerabilityIntelligence             = sdkscope.KindVulnerabilityIntelligence
	MaxRecordedStreamDroppedPaths             = sdkscope.MaxRecordedStreamDroppedPaths
	ReconcileReasonReindexRequested           = sdkscope.ReconcileReasonReindexRequested
	ReconcileReasonRepositoryReindexRequested = sdkscope.ReconcileReasonRepositoryReindexRequested
	ReconcileReasonRequestStale               = sdkscope.ReconcileReasonRequestStale
	SecurityAlertTargetSetHashPayloadKey      = sdkscope.SecurityAlertTargetSetHashPayloadKey
	SecurityAlertTargetSetPayloadKey          = sdkscope.SecurityAlertTargetSetPayloadKey
	TriggerKindSnapshot                       = sdkscope.TriggerKindSnapshot
)

// Variables and functions aliasing sdkscope for core callers.
var (
	NewSecurityAlertTargetSet   = sdkscope.NewSecurityAlertTargetSet
	NormalizeStreamDroppedPaths = sdkscope.NormalizeStreamDroppedPaths
)
