// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tf

import "github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"

// ResourceAddressKey aliases the canonical Layer 0 Terraform resource address
// key normalizer in contract/model/tfaddr.
var ResourceAddressKey = tfaddr.ResourceAddressKey

// ParseModuleChainAndResource aliases the canonical Layer 0 Terraform
// module-chain parser in contract/model/tfaddr.
var ParseModuleChainAndResource = tfaddr.ParseModuleChainAndResource

// StripTrailingIndexSuffix aliases the canonical Layer 0 Terraform
// index-suffix stripper in contract/model/tfaddr.
var StripTrailingIndexSuffix = tfaddr.StripTrailingIndexSuffix
