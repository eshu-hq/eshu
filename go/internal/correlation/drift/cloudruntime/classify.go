// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudruntime

import clouddrift "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"

// FindingKind aliases the Layer 0 cloud-runtime finding kind.
type FindingKind = clouddrift.FindingKind

// Cloud-runtime finding kinds aliasing the Layer 0 contract.
const (
	FindingKindOrphanedCloudResource       = clouddrift.FindingKindOrphanedCloudResource
	FindingKindUnmanagedCloudResource      = clouddrift.FindingKindUnmanagedCloudResource
	FindingKindUnknownCloudResource        = clouddrift.FindingKindUnknownCloudResource
	FindingKindAmbiguousCloudResource      = clouddrift.FindingKindAmbiguousCloudResource
	FindingKindImageVersionDrift           = clouddrift.FindingKindImageVersionDrift
	FindingKindValueComparisonInconclusive = clouddrift.FindingKindValueComparisonInconclusive
)

// Management statuses aliasing the Layer 0 contract.
const (
	ManagementStatusTerraformStateOnly = clouddrift.ManagementStatusTerraformStateOnly
	ManagementStatusCloudOnly          = clouddrift.ManagementStatusCloudOnly
	ManagementStatusAmbiguous          = clouddrift.ManagementStatusAmbiguous
	ManagementStatusUnknown            = clouddrift.ManagementStatusUnknown
)

// ModuleBacking aliases the Layer 0 external Terraform module backing record.
type ModuleBacking = clouddrift.ModuleBacking

// ResourceRow aliases the Layer 0 normalized cloud/state/config resource row.
type ResourceRow = clouddrift.ResourceRow

// DriftedAttribute aliases the Layer 0 drifted attribute pair.
type DriftedAttribute = clouddrift.DriftedAttribute

// ValueComparison aliases the Layer 0 value-drift comparison summary.
type ValueComparison = clouddrift.ValueComparison

// Classify aliases the Layer 0 cloud-runtime drift classifier.
var Classify = clouddrift.Classify

// ClassifyValueComparison aliases the Layer 0 value-drift comparator.
var ClassifyValueComparison = clouddrift.ClassifyValueComparison

// ClassifyValueDrift aliases the Layer 0 drifted-attribute projector.
var ClassifyValueDrift = clouddrift.ClassifyValueDrift

// ClassifyContainerImageDrift aliases the Layer 0 ECS container-image drift comparator.
var ClassifyContainerImageDrift = clouddrift.ClassifyContainerImageDrift

const (
	containerImageAttributeKey    = clouddrift.ContainerImageAttributeKey
	ecsTaskDefinitionResourceType = clouddrift.ECSTaskDefinitionResourceType
)
