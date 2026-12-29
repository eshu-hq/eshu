// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import cloudinvcontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"

// AllowlistedCloudResourceResourceTypes aliases the Layer 0 allowlisted resource types.
var AllowlistedCloudResourceResourceTypes = cloudinvcontract.AllowlistedCloudResourceResourceTypes

// IsAllowlistedCloudResourceAttributeKey aliases the Layer 0 attribute key allowlist predicate.
var IsAllowlistedCloudResourceAttributeKey = cloudinvcontract.IsAllowlistedCloudResourceAttributeKey

// IsAllowlistedCloudResourceBoolAttributeKey aliases the Layer 0 boolean attribute key predicate.
var IsAllowlistedCloudResourceBoolAttributeKey = cloudinvcontract.IsAllowlistedCloudResourceBoolAttributeKey

// ExtractAllowlistedCloudResourceAttributes aliases the Layer 0 non-secret attribute extractor.
var ExtractAllowlistedCloudResourceAttributes = cloudinvcontract.ExtractAllowlistedCloudResourceAttributes
