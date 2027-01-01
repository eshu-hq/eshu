// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import sdkmanifest "github.com/eshu-hq/eshu-sdk/rulepack/manifest"

// ManifestAPIVersion is the only manifest api_version this package accepts.
const ManifestAPIVersion = sdkmanifest.ManifestAPIVersion

// ManifestFileName is the manifest every pack directory carries beside its
// pack documents.
const ManifestFileName = sdkmanifest.ManifestFileName

// MaxManifestBytes and MaxPackFileBytes cap what the loaders read before any
// decode runs, so an oversized file cannot exhaust memory.
const (
	MaxManifestBytes = sdkmanifest.MaxManifestBytes
	MaxPackFileBytes = sdkmanifest.MaxPackFileBytes
)

// ErrManifest wraps every manifest decode or validation failure.
var ErrManifest = sdkmanifest.ErrManifest

// PropertyType names the native Neo4j value type a rule-pack manifest coerces
// a string-encoded intent property into before writing to the graph.
type PropertyType = sdkmanifest.PropertyType

// Supported manifest property_types values.
const (
	PropertyTypeString     = sdkmanifest.PropertyTypeString
	PropertyTypeBool       = sdkmanifest.PropertyTypeBool
	PropertyTypeInt        = sdkmanifest.PropertyTypeInt
	PropertyTypeStringList = sdkmanifest.PropertyTypeStringList
)

// Supported manifest delta_retraction modes.
const (
	DeltaRetractionRepoPathFenced          = sdkmanifest.DeltaRetractionRepoPathFenced
	DeltaRetractionCandidatePathsWholeRepo = sdkmanifest.DeltaRetractionCandidatePathsWholeRepo
)

// DeltaRetraction configures repository-scoped delta-aware retraction for a
// git-backed rule pack so incremental delta generations never wipe unchanged
// files while full generations still sweep the whole repository.
type DeltaRetraction = sdkmanifest.DeltaRetraction

// Manifest lists the packs one directory contributes and the host-side wiring
// and grants each pack runs under.
type Manifest = sdkmanifest.Manifest

// Entry is one pack's wiring and grants.
type Entry = sdkmanifest.Entry

// Grants is the closed set of graph vocabulary a pack may write.
type Grants = sdkmanifest.Grants

// EdgeBinding names the endpoint node labels and identity keys of one edge type.
type EdgeBinding = sdkmanifest.EdgeBinding

// DecodeManifest strictly parses a manifest document. Unknown fields, a second
// document, and an unsupported api_version are errors.
func DecodeManifest(data []byte) (Manifest, error) {
	return sdkmanifest.DecodeManifest(data)
}
