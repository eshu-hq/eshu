// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

// AddressedRow couples one ARN with the optional AWS cloud, Terraform-state,
// and Terraform-config views the classifier needs.
type AddressedRow struct {
	ARN               string
	ResourceType      string
	Cloud             *ResourceRow
	State             *ResourceRow
	Config            *ResourceRow
	FindingKind       FindingKind
	ManagementStatus  string
	MissingEvidence   []string
	WarningFlags      []string
	RecommendedAction string
}
