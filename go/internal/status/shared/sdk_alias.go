// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import sdkshared "github.com/eshu-hq/eshu-sdk/runtimecontract/status/shared"

// NamedCount aliases sdkshared.NamedCount for core callers.
type NamedCount = sdkshared.NamedCount

// NamedCountJSON aliases sdkshared.NamedCountJSON for core callers.
type NamedCountJSON = sdkshared.NamedCountJSON

// Variables and functions aliasing sdkshared for core callers.
var (
	CountMap             = sdkshared.CountMap
	FormatTotals         = sdkshared.FormatTotals
	NamedCountsJSON      = sdkshared.NamedCountsJSON
	NonNegativeDuration  = sdkshared.NonNegativeDuration
	NullableRFC3339Value = sdkshared.NullableRFC3339Value
)
