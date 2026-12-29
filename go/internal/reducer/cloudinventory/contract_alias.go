// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import inventorycontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"

// SourceLayer aliases the Layer 0 contract definition.
type SourceLayer = inventorycontract.SourceLayer

// Source layer constants aliasing the Layer 0 definitions.
const (
	SourceLayerDeclared = inventorycontract.SourceLayerDeclared
	SourceLayerApplied  = inventorycontract.SourceLayerApplied
	SourceLayerObserved = inventorycontract.SourceLayerObserved
)

// CloudInventoryRecord aliases the Layer 0 contract definition.
type CloudInventoryRecord = inventorycontract.CloudInventoryRecord

// CloudInventoryEvidenceLoader aliases the Layer 0 contract port.
type CloudInventoryEvidenceLoader = inventorycontract.CloudInventoryEvidenceLoader

// CloudIdentityPolicyEvidenceRecord aliases the Layer 0 contract definition.
type CloudIdentityPolicyEvidenceRecord = inventorycontract.CloudIdentityPolicyEvidenceRecord

// CloudIdentityPolicyEvidenceLoader aliases the Layer 0 contract port.
type CloudIdentityPolicyEvidenceLoader = inventorycontract.CloudIdentityPolicyEvidenceLoader

// CloudResourceChangeEvidenceRecord aliases the Layer 0 contract definition.
type CloudResourceChangeEvidenceRecord = inventorycontract.CloudResourceChangeEvidenceRecord

// CloudResourceChangeEvidenceLoader aliases the Layer 0 contract port.
type CloudResourceChangeEvidenceLoader = inventorycontract.CloudResourceChangeEvidenceLoader

// CloudTagEvidenceRecord aliases the Layer 0 contract definition.
type CloudTagEvidenceRecord = inventorycontract.CloudTagEvidenceRecord

// CloudTagEvidenceLoader aliases the Layer 0 contract port.
type CloudTagEvidenceLoader = inventorycontract.CloudTagEvidenceLoader
