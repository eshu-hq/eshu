// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"

// ErrGenerationFetchTimeout aliases the Layer 0 fetch timeout sentinel.
var ErrGenerationFetchTimeout = projectorcontract.ErrGenerationFetchTimeout

// NewGenerationFetchTimeoutError aliases the Layer 0 fetch timeout wrapper.
var NewGenerationFetchTimeoutError = projectorcontract.NewGenerationFetchTimeoutError
