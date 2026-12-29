// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"

// MaxCatalogReferenceTokenBytes aliases the Layer 0 token byte limit.
const MaxCatalogReferenceTokenBytes = relcontract.MaxCatalogReferenceTokenBytes

// UnconditionalPayloadMarkers aliases the Layer 0 unconditional payload markers.
var UnconditionalPayloadMarkers = relcontract.UnconditionalPayloadMarkers

// CatalogRepoIDValues aliases the Layer 0 catalog repo-ID value extractor.
var CatalogRepoIDValues = relcontract.CatalogRepoIDValues

// CatalogReferenceKey aliases the Layer 0 catalog reference key normalizer.
var CatalogReferenceKey = relcontract.CatalogReferenceKey

// CatalogReferenceTokenStream aliases the Layer 0 reference token stream builder.
var CatalogReferenceTokenStream = relcontract.CatalogReferenceTokenStream

// CatalogReferenceTokensFromJSON aliases the Layer 0 JSON token extractor.
var CatalogReferenceTokensFromJSON = relcontract.CatalogReferenceTokensFromJSON

// CatalogPayloadAnchors aliases the Layer 0 payload anchor extractor.
var CatalogPayloadAnchors = relcontract.CatalogPayloadAnchors

// CatalogNonRepoIDPayloadAnchors aliases the Layer 0 non-repo-ID anchor extractor.
var CatalogNonRepoIDPayloadAnchors = relcontract.CatalogNonRepoIDPayloadAnchors
