// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import "github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"

// ResourceAddressKey returns a deterministic matching key for a canonical
// Terraform resource address. It aliases tfaddr.ResourceAddressKey, the single
// source of truth; see that function for the normalization contract and the
// fail-closed rule.
var ResourceAddressKey = tfaddr.ResourceAddressKey

// ParseModuleChainAndResource splits a Terraform resource address into its
// unindexed module call chain and its normalized trailing resource address.
// It aliases tfaddr.ParseModuleChainAndResource, the single source of truth;
// see that function for the contract.
var ParseModuleChainAndResource = tfaddr.ParseModuleChainAndResource

// StripTrailingIndexSuffix removes a well-formed trailing "[INDEX]" bracket
// group from address. It aliases tfaddr.StripTrailingIndexSuffix, the single
// source of truth; see that function for the contract.
var StripTrailingIndexSuffix = tfaddr.StripTrailingIndexSuffix
