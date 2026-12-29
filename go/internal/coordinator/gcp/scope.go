// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"strings"

	gcpcontract "github.com/eshu-hq/eshu/go/internal/contract/freshness/gcp"
)

// CollectorKind is the durable collector_kind value for GCP cloud facts and
// the first segment of every derived GCP scope id.
const CollectorKind = "gcp"

// unknownLabel is the bounded fallback used when a normalized telemetry-safe
// label cannot be derived from provider input.
const unknownLabel = "unknown"

// globalLocation is the normalized location bucket for resources with no
// provider location.
const globalLocation = "global"

// ParentScopeKind aliases the Layer 0 contract enum.
type ParentScopeKind = gcpcontract.ParentScopeKind

// Parent scope kind constants aliasing the Layer 0 contract definitions.
const (
	ParentScopeOrganization = gcpcontract.ParentScopeOrganization
	ParentScopeFolder       = gcpcontract.ParentScopeFolder
	ParentScopeProject      = gcpcontract.ParentScopeProject
)

// DeriveScopeID builds the stable Eshu scope id for a bounded GCP shard in
// the contract form
// gcp:<parent_kind>:<parent_id>:<asset_family>:<content_family>:<location_bucket>.
func DeriveScopeID(kind ParentScopeKind, parentID, assetFamily, contentFamily, locationBucket string) string {
	return strings.Join([]string{
		CollectorKind,
		string(kind),
		strings.TrimSpace(parentID),
		strings.TrimSpace(assetFamily),
		strings.TrimSpace(contentFamily),
		strings.TrimSpace(locationBucket),
	}, ":")
}

// AssetTypeFamily derives the bounded asset family from a Cloud Asset
// Inventory asset type such as "compute.googleapis.com/Instance". It returns
// the service segment ("compute") which is safe as a telemetry label, or
// "unknown" when the asset type is blank or malformed.
func AssetTypeFamily(assetType string) string {
	trimmed := strings.TrimSpace(assetType)
	if trimmed == "" {
		return unknownLabel
	}
	host, _, ok := strings.Cut(trimmed, "/")
	if !ok || host == "" {
		return unknownLabel
	}
	service, _, found := strings.Cut(host, ".")
	if !found || service == "" {
		return unknownLabel
	}
	return strings.ToLower(service)
}

// LocationBucket normalizes a provider location into a bounded, lower-cased
// location bucket. A blank location normalizes to "global".
func LocationBucket(location string) string {
	trimmed := strings.TrimSpace(location)
	if trimmed == "" {
		return globalLocation
	}
	return strings.ToLower(trimmed)
}
