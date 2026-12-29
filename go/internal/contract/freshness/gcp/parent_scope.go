// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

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
