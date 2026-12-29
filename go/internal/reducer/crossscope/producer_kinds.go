// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossscope

import (
	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// CollectorKindForProducerDomain aliases the Layer 0 producer collector-kind lookup.
var CollectorKindForProducerDomain = crossscopecontract.CollectorKindForProducerDomain[reducercontract.Domain]
