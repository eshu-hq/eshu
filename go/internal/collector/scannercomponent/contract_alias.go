// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scannercomponent

import scannercontract "github.com/eshu-hq/eshu/go/internal/contract/scanner"

// GoModulePageWindow aliases the Layer 0 contract function.
var GoModulePageWindow = scannercontract.GoModulePageWindow

// GoModuleRepository aliases the Layer 0 contract definition.
type GoModuleRepository = scannercontract.GoModuleRepository

// GoModuleRepositoryFilter aliases the Layer 0 contract definition.
type GoModuleRepositoryFilter = scannercontract.GoModuleRepositoryFilter

// GoModuleRepositoryPage aliases the Layer 0 contract definition.
type GoModuleRepositoryPage = scannercontract.GoModuleRepositoryPage

// GoReachabilityScopeID aliases the Layer 0 contract function.
var GoReachabilityScopeID = scannercontract.GoReachabilityScopeID

// GoReachabilityTarget aliases the Layer 0 contract definition.
type GoReachabilityTarget = scannercontract.GoReachabilityTarget

// ParseGoReachabilityScopeID aliases the Layer 0 contract function.
var ParseGoReachabilityScopeID = scannercontract.ParseGoReachabilityScopeID

// RequestedScopeSet aliases the Layer 0 contract definition.
type RequestedScopeSet = scannercontract.RequestedScopeSet

// ResolveGoReachabilityTarget aliases the Layer 0 contract function.
var ResolveGoReachabilityTarget = scannercontract.ResolveGoReachabilityTarget

// StaleEvidenceFence aliases the Layer 0 contract definition.
type StaleEvidenceFence = scannercontract.StaleEvidenceFence

// StaleEvidenceFenceResult aliases the Layer 0 contract definition.
type StaleEvidenceFenceResult = scannercontract.StaleEvidenceFenceResult

// ValidCloneURL aliases the Layer 0 contract function.
var ValidCloneURL = scannercontract.ValidCloneURL

// TargetKind aliases the Layer 0 contract definition.
type TargetKind = scannercontract.TargetKind

// Constants aliasing the Layer 0 definitions.
const (
	GoReachabilityScopePrefix  = scannercontract.GoReachabilityScopePrefix
	InstallationOwnerKeyPrefix = scannercontract.InstallationOwnerKeyPrefix
	GoModulePageSize           = scannercontract.GoModulePageSize
	EcosystemGo                = scannercontract.EcosystemGo
	TargetRepository           = scannercontract.TargetRepository
	TargetImage                = scannercontract.TargetImage
	TargetArtifact             = scannercontract.TargetArtifact
)
