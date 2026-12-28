// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package truth

import sdktruth "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"

// Citation aliases sdktruth.Citation for core callers.
type Citation = sdktruth.Citation

// Contract aliases sdktruth.Contract for core callers.
type Contract = sdktruth.Contract

// Evidence aliases sdktruth.Evidence for core callers.
type Evidence = sdktruth.Evidence

// Layer aliases sdktruth.Layer for core callers.
type Layer = sdktruth.Layer

// Provenance aliases sdktruth.Provenance for core callers.
type Provenance = sdktruth.Provenance

// ProvenanceBasis aliases sdktruth.ProvenanceBasis for core callers.
type ProvenanceBasis = sdktruth.ProvenanceBasis

// Constants aliasing sdktruth for core callers.
const (
	LayerAppliedDeclaration        = sdktruth.LayerAppliedDeclaration
	LayerCanonicalAsset            = sdktruth.LayerCanonicalAsset
	LayerObservedResource          = sdktruth.LayerObservedResource
	LayerSourceDeclaration         = sdktruth.LayerSourceDeclaration
	ProvenanceBasisAssertion       = sdktruth.ProvenanceBasisAssertion
	ProvenanceBasisDerived         = sdktruth.ProvenanceBasisDerived
	ProvenanceBasisGraphProjection = sdktruth.ProvenanceBasisGraphProjection
	ProvenanceBasisSourceContent   = sdktruth.ProvenanceBasisSourceContent
)

// Variables and functions aliasing sdktruth for core callers.
var (
	ParseLayer = sdktruth.ParseLayer
)
