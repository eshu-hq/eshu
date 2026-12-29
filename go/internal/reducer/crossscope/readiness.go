// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossscope

import (
	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ProducerNotReadyFailureClass aliases the Layer 0 non-counting readiness class.
const ProducerNotReadyFailureClass = crossscopecontract.ProducerNotReadyFailureClass

// ProducerNotReadyError aliases the Layer 0 cross-scope producer-readiness error.
type ProducerNotReadyError = crossscopecontract.ProducerNotReadyError[reducercontract.Domain]

// NewProducerNotReadyError builds the readiness error for a consumer whose
// declared producers have not activated for this scope/generation.
func NewProducerNotReadyError(
	consumerDomain reducercontract.Domain,
	scopeID string,
	generationID string,
	producerDomains []reducercontract.Domain,
) ProducerNotReadyError {
	return crossscopecontract.NewProducerNotReadyError(consumerDomain, scopeID, generationID, producerDomains)
}
