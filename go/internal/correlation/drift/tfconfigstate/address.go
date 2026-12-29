// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

// ResourceAddressKey returns a deterministic matching key for a canonical
// Terraform resource address. It delegates to tfaddr.ResourceAddressKey,
// the single source of truth; see that function for the normalization
// contract and the fail-closed rule.
func ResourceAddressKey(address string) (string, bool) {
	return tfaddr.ResourceAddressKey(address)
}

// ParseModuleChainAndResource splits a Terraform resource address into its
// unindexed module call chain and its normalized trailing resource address.
// It delegates to tfaddr.ParseModuleChainAndResource, the single source of
// truth; see that function for the contract.
func ParseModuleChainAndResource(address string) (moduleNames []string, resourceAddr string, ok bool) {
	return tfaddr.ParseModuleChainAndResource(address)
}

// StripTrailingIndexSuffix removes a well-formed trailing "[INDEX]" bracket
// group from address. It delegates to tfaddr.StripTrailingIndexSuffix, the
// single source of truth; see that function for the contract.
func StripTrailingIndexSuffix(address string) (string, bool) {
	return tfaddr.StripTrailingIndexSuffix(address)
}
