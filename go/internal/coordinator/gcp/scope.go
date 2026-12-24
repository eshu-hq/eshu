// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import "strings"

// CollectorKind is the durable collector_kind value for GCP cloud facts and
// the first segment of every derived GCP scope id.
const CollectorKind = "gcp"

// unknownLabel is the bounded fallback used when a normalized telemetry-safe
// label cannot be derived from provider input.
const unknownLabel = "unknown"

// globalLocation is the normalized location bucket for resources with no
// provider location.
const globalLocation = "global"

// ParentScopeKind enumerates the Cloud Asset Inventory parent scope kinds a
// GCP collector claim can shard by. Values are bounded enums safe for
// telemetry labels and scope identity; they never carry provider numbers or
// names.
type ParentScopeKind string

const (
	// ParentScopeOrganization is an organization-level CAI parent scope.
	ParentScopeOrganization ParentScopeKind = "organization"
	// ParentScopeFolder is a folder-level CAI parent scope.
	ParentScopeFolder ParentScopeKind = "folder"
	// ParentScopeProject is a project-level CAI parent scope.
	ParentScopeProject ParentScopeKind = "project"
)

// Valid reports whether the parent scope kind is one of the bounded enum
// values.
func (p ParentScopeKind) Valid() bool {
	switch p {
	case ParentScopeOrganization, ParentScopeFolder, ParentScopeProject:
		return true
	default:
		return false
	}
}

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

// ProjectIDFromFullName extracts the project id segment from a Cloud Asset
// Inventory full resource name such as
// "//compute.googleapis.com/projects/my-project/zones/.../instances/vm-1".
// It returns an empty string when the full resource name carries no projects
// segment.
func ProjectIDFromFullName(fullName string) string {
	trimmed := strings.TrimSpace(fullName)
	if trimmed == "" {
		return ""
	}
	segments := strings.Split(trimmed, "/")
	for i := 0; i < len(segments)-1; i++ {
		if segments[i] == "projects" {
			return segments[i+1]
		}
	}
	return ""
}
