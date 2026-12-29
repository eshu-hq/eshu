// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import cloudinvcontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"

// Provider tokens aliasing the Layer 0 cloud inventory identity contract.
const (
	ProviderAWS        = cloudinvcontract.ProviderAWS
	ProviderGCP        = cloudinvcontract.ProviderGCP
	ProviderAzure      = cloudinvcontract.ProviderAzure
	ProviderCloudflare = cloudinvcontract.ProviderCloudflare
)

// ResolutionOutcome aliases the Layer 0 provider-identity resolution outcome.
type ResolutionOutcome = cloudinvcontract.ResolutionOutcome

// Resolution outcomes aliasing the Layer 0 contract.
const (
	ResolutionOutcomeAdmitted    = cloudinvcontract.ResolutionOutcomeAdmitted
	ResolutionOutcomeUnresolved  = cloudinvcontract.ResolutionOutcomeUnresolved
	ResolutionOutcomeAmbiguous   = cloudinvcontract.ResolutionOutcomeAmbiguous
	ResolutionOutcomeUnsupported = cloudinvcontract.ResolutionOutcomeUnsupported
)

// Resolution aliases the Layer 0 provider-identity resolution record.
type Resolution = cloudinvcontract.Resolution

// NormalizeProvider aliases the Layer 0 provider normalizer.
var NormalizeProvider = cloudinvcontract.NormalizeProvider

// ResolveProviderIdentity aliases the Layer 0 canonical identity resolver.
var ResolveProviderIdentity = cloudinvcontract.ResolveProviderIdentity
