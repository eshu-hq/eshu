// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// OCIRegistrySupplyChainImpactFilterBinding declares this package's verified
// reducer consumption of oci_registry image index, manifest, referrer, and tag
// observation facts for active-evidence filter derivation and provenance bounds
// (issue #6629). Build-time metadata only.
var OCIRegistrySupplyChainImpactFilterBinding = contract.Bind(contract.Binding{
	ID:         "evidence/evidence_supply_chain_impact_filter_oci_registry",
	FamilyID:   "oci_registry",
	ReducerDir: "go/internal/reducer/supplychain/evidence",
	Symbol:     "SupplyChainImpactFilter",
	Kinds: []string{
		"oci_registry.image_index",
		"oci_registry.image_manifest",
		"oci_registry.image_referrer",
		"oci_registry.image_tag_observation",
	},
})
