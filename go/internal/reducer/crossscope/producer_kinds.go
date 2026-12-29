// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossscope

import (
	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// CollectorKindForProducerDomain maps a producer reducer domain to the
// collector kind whose ingestion scopes publish that domain's output.
func CollectorKindForProducerDomain(producer reducercontract.Domain) (string, bool) {
	return crossscopecontract.CollectorKindForProducerDomain(producer)
}
