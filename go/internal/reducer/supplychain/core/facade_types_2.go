// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	scevidence "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scwinners "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// SupplyChainImpactWriteResult aliases the extracted writer.SupplyChainImpactWriteResult type for compatibility.
type SupplyChainImpactWriteResult = scwriter.SupplyChainImpactWriteResult

// SupplyChainImpactWriter aliases the extracted writer.SupplyChainImpactWriter type for compatibility.
type SupplyChainImpactWriter = scwriter.SupplyChainImpactWriter

// SupplyChainReachability aliases the extracted finding.SupplyChainReachability type for compatibility.
type SupplyChainReachability = scfinding.SupplyChainReachability

// SupplyChainReachabilityState aliases the extracted finding.SupplyChainReachabilityState type for compatibility.
type SupplyChainReachabilityState = scfinding.SupplyChainReachabilityState

// SupplyChainServiceWorkloadPair aliases the extracted finding.SupplyChainServiceWorkloadPair type for compatibility.
type SupplyChainServiceWorkloadPair = scfinding.SupplyChainServiceWorkloadPair

// SupplyChainSuppressionDecision aliases the extracted finding.SupplyChainSuppressionDecision type for compatibility.
type SupplyChainSuppressionDecision = scfinding.SupplyChainSuppressionDecision

// SupplyChainSuppressionState aliases the extracted finding.SupplyChainSuppressionState type for compatibility.
type SupplyChainSuppressionState = scfinding.SupplyChainSuppressionState

// VulnCatalogCPEKey aliases the extracted evidence.VulnCatalogCPEKey type for compatibility.
type VulnCatalogCPEKey = scevidence.VulnCatalogCPEKey

// VulnCatalogPackageKey aliases the extracted evidence.VulnCatalogPackageKey type for compatibility.
type VulnCatalogPackageKey = scevidence.VulnCatalogPackageKey

// WinnersDirtyIdentifier aliases the extracted winners.WinnersDirtyIdentifier type for compatibility.
type WinnersDirtyIdentifier = scwinners.WinnersDirtyIdentifier

// WinnersTriggerCaptured aliases the extracted winners.WinnersTriggerCaptured type for compatibility.
type WinnersTriggerCaptured = scwinners.WinnersTriggerCaptured
