// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// ParseClaimPlaneURL validates the claim-plane base URL using the canonical
// claimplane.ParseClaimPlaneURL rule so collectors, the status summary writer,
// and live status stores share one strict validator.
var ParseClaimPlaneURL = claimplane.ParseClaimPlaneURL
