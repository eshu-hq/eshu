// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// PackageNameFromPURL forwards to [payloadcore.PackageNameFromPURL].
func PackageNameFromPURL(raw string) string {
	return payloadcore.PackageNameFromPURL(raw)
}

// PackageNameFromPackageID forwards to [payloadcore.PackageNameFromPackageID].
func PackageNameFromPackageID(raw string) string {
	return payloadcore.PackageNameFromPackageID(raw)
}
