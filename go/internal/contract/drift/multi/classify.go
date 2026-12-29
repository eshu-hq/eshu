// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package multi

import (
	"strings"

	cloudinventory "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
)

// Classify returns the provider-neutral cloud-runtime finding for one canonical
// identity join, or an empty kind when observed, state, and config converge.
func Classify(cloud, state, config *cloudruntime.ResourceRow) cloudruntime.FindingKind {
	return cloudruntime.Classify(cloud, state, config)
}

// Row couples one canonical cloud_resource_uid with the observed cloud,
// Terraform-state, and Terraform-config views the classifier joins.
type Row struct {
	Provider          string
	RawIdentity       string
	CloudResourceUID  string
	ResourceType      string
	ScopeID           string
	Cloud             *cloudruntime.ResourceRow
	State             *cloudruntime.ResourceRow
	Config            *cloudruntime.ResourceRow
	FindingKind       cloudruntime.FindingKind
	ManagementStatus  string
	MissingEvidence   []string
	WarningFlags      []string
	RecommendedAction string
}

// EffectiveFindingKind returns the row's finding kind, preferring an explicit
// override over the structural cloud/state/config join.
func (r Row) EffectiveFindingKind() cloudruntime.FindingKind {
	if r.FindingKind != "" {
		return r.FindingKind
	}
	return Classify(r.Cloud, r.State, r.Config)
}

// ResolveUID returns the canonical cloud_resource_uid for the row.
func (r Row) ResolveUID() (string, bool) {
	if uid := strings.TrimSpace(r.CloudResourceUID); uid != "" {
		return uid, true
	}
	resolution := cloudinventory.ResolveProviderIdentity(r.Provider, r.RawIdentity)
	if resolution.Outcome != cloudinventory.ResolutionOutcomeAdmitted {
		return "", false
	}
	return resolution.CloudResourceUID, true
}
