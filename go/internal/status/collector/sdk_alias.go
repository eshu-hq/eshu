// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import sdkcollector "github.com/eshu-hq/eshu-sdk/runtimecontract/status/collector"

// AcknowledgedFailure aliases sdkcollector.AcknowledgedFailure for core callers.
type AcknowledgedFailure = sdkcollector.AcknowledgedFailure

// AcknowledgedFailureJSON aliases sdkcollector.AcknowledgedFailureJSON for core callers.
type AcknowledgedFailureJSON = sdkcollector.AcknowledgedFailureJSON

// BackpressureJSON aliases sdkcollector.BackpressureJSON for core callers.
type BackpressureJSON = sdkcollector.BackpressureJSON

// BackpressureSnapshot aliases sdkcollector.BackpressureSnapshot for core callers.
type BackpressureSnapshot = sdkcollector.BackpressureSnapshot

// CatalogEntry aliases sdkcollector.CatalogEntry for core callers.
type CatalogEntry = sdkcollector.CatalogEntry

// Evidence aliases sdkcollector.Evidence for core callers.
type Evidence = sdkcollector.Evidence

// FactEvidence aliases sdkcollector.FactEvidence for core callers.
type FactEvidence = sdkcollector.FactEvidence

// FamilyProof aliases sdkcollector.FamilyProof for core callers.
type FamilyProof = sdkcollector.FamilyProof

// GenerationDeadLetterJSON aliases sdkcollector.GenerationDeadLetterJSON for core callers.
type GenerationDeadLetterJSON = sdkcollector.GenerationDeadLetterJSON

// GenerationDeadLetterSnapshot aliases sdkcollector.GenerationDeadLetterSnapshot for core callers.
type GenerationDeadLetterSnapshot = sdkcollector.GenerationDeadLetterSnapshot

// InstanceSummary aliases sdkcollector.InstanceSummary for core callers.
type InstanceSummary = sdkcollector.InstanceSummary

// PromotionOptions aliases sdkcollector.PromotionOptions for core callers.
type PromotionOptions = sdkcollector.PromotionOptions

// PromotionProof aliases sdkcollector.PromotionProof for core callers.
type PromotionProof = sdkcollector.PromotionProof

// PromotionProofJSON aliases sdkcollector.PromotionProofJSON for core callers.
type PromotionProofJSON = sdkcollector.PromotionProofJSON

// RetiredInstance aliases sdkcollector.RetiredInstance for core callers.
type RetiredInstance = sdkcollector.RetiredInstance

// RetiredInstanceJSON aliases sdkcollector.RetiredInstanceJSON for core callers.
type RetiredInstanceJSON = sdkcollector.RetiredInstanceJSON

// RuntimeStatus aliases sdkcollector.RuntimeStatus for core callers.
type RuntimeStatus = sdkcollector.RuntimeStatus

// RuntimeStatusJSON aliases sdkcollector.RuntimeStatusJSON for core callers.
type RuntimeStatusJSON = sdkcollector.RuntimeStatusJSON

// SourcePacingJSON aliases sdkcollector.SourcePacingJSON for core callers.
type SourcePacingJSON = sdkcollector.SourcePacingJSON

// SourcePacingSnapshot aliases sdkcollector.SourcePacingSnapshot for core callers.
type SourcePacingSnapshot = sdkcollector.SourcePacingSnapshot

// TerminalFailure aliases sdkcollector.TerminalFailure for core callers.
type TerminalFailure = sdkcollector.TerminalFailure

// VulnerabilitySourceJSON aliases sdkcollector.VulnerabilitySourceJSON for core callers.
type VulnerabilitySourceJSON = sdkcollector.VulnerabilitySourceJSON

// VulnerabilitySourceState aliases sdkcollector.VulnerabilitySourceState for core callers.
type VulnerabilitySourceState = sdkcollector.VulnerabilitySourceState

// Constants aliasing sdkcollector for core callers.
const (
	CollectorClaimDirect         = sdkcollector.CollectorClaimDirect
	CollectorClaimDriven         = sdkcollector.CollectorClaimDriven
	CollectorClaimNone           = sdkcollector.CollectorClaimNone
	CollectorClaimRegistration   = sdkcollector.CollectorClaimRegistration
	DefaultPromotionStaleAfter   = sdkcollector.DefaultPromotionStaleAfter
	EvidenceSourceCleanScan      = sdkcollector.EvidenceSourceCleanScan
	ExtensionDefinedFailureToken = sdkcollector.ExtensionDefinedFailureToken
	PromotionDisabled            = sdkcollector.PromotionDisabled
	PromotionFailed              = sdkcollector.PromotionFailed
	PromotionGated               = sdkcollector.PromotionGated
	PromotionImplemented         = sdkcollector.PromotionImplemented
	PromotionPartial             = sdkcollector.PromotionPartial
	PromotionPermissionHidden    = sdkcollector.PromotionPermissionHidden
	PromotionStale               = sdkcollector.PromotionStale
	PromotionUnsupported         = sdkcollector.PromotionUnsupported
	ReadbackAvailable            = sdkcollector.ReadbackAvailable
	ReadbackPending              = sdkcollector.ReadbackPending
	ReadbackUnavailable          = sdkcollector.ReadbackUnavailable
	RuntimeCoordinatorManaged    = sdkcollector.RuntimeCoordinatorManaged
	RuntimeDirectMode            = sdkcollector.RuntimeDirectMode
	RuntimeDisabled              = sdkcollector.RuntimeDisabled
	RuntimeProfileGated          = sdkcollector.RuntimeProfileGated
	RuntimeUnregistered          = sdkcollector.RuntimeUnregistered
	UnknownFailureToken          = sdkcollector.UnknownFailureToken
)

// Variables and functions aliasing sdkcollector for core callers.
var (
	BackpressureJSONRows              = sdkcollector.BackpressureJSONRows
	BoundedFailureClassForInstance    = sdkcollector.BoundedFailureClassForInstance
	BoundedFailureClassForKind        = sdkcollector.BoundedFailureClassForKind
	BoundedFailureClasses             = sdkcollector.BoundedFailureClasses
	BoundedFailureOperation           = sdkcollector.BoundedFailureOperation
	CloneBackpressure                 = sdkcollector.CloneBackpressure
	CloneFactEvidence                 = sdkcollector.CloneFactEvidence
	CloneGenerationDeadLetterSnapshot = sdkcollector.CloneGenerationDeadLetterSnapshot
	CloneSourcePacing                 = sdkcollector.CloneSourcePacing
	CloneVulnerabilitySourceStates    = sdkcollector.CloneVulnerabilitySourceStates
	DefaultCatalog                    = sdkcollector.DefaultCatalog
	FailureClassesForKind             = sdkcollector.FailureClassesForKind
	GenerationDeadLetterJSONFrom      = sdkcollector.GenerationDeadLetterJSONFrom
	KnownKinds                        = sdkcollector.KnownKinds
	PresentCatalog                    = sdkcollector.PresentCatalog
	PromotionProofs                   = sdkcollector.PromotionProofs
	PromotionProofsJSON               = sdkcollector.PromotionProofsJSON
	RenderBackpressureLines           = sdkcollector.RenderBackpressureLines
	RenderGenerationDeadLetterLine    = sdkcollector.RenderGenerationDeadLetterLine
	RenderPromotionProofLines         = sdkcollector.RenderPromotionProofLines
	RenderRuntimeStatusLines          = sdkcollector.RenderRuntimeStatusLines
	RenderSourcePacingLines           = sdkcollector.RenderSourcePacingLines
	RenderVulnerabilitySourceLines    = sdkcollector.RenderVulnerabilitySourceLines
	RollupFamilyProofs                = sdkcollector.RollupFamilyProofs
	RuntimeStatuses                   = sdkcollector.RuntimeStatuses
	RuntimeStatusesJSON               = sdkcollector.RuntimeStatusesJSON
	SourcePacingJSONRows              = sdkcollector.SourcePacingJSONRows
	VulnerabilitySourcesJSON          = sdkcollector.VulnerabilitySourcesJSON
)
