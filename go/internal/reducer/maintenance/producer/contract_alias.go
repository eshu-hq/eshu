// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import producercontract "github.com/eshu-hq/eshu/go/internal/contract/maint/producer"

// Producer settle outcome constants aliasing the Layer 0 definitions.
const (
	OutcomeCompleted    = producercontract.OutcomeCompleted
	OutcomeObsolete     = producercontract.OutcomeObsolete
	OutcomeNotOwner     = producercontract.OutcomeNotOwner
	OutcomeMissing      = producercontract.OutcomeMissing
	OutcomeInapplicable = producercontract.OutcomeInapplicable
)

const (
	producerActivationOutcomeLeaseLost = "lease_lost"
	producerActivationOutcomeError     = "error"
)

// ErrLeaseLost aliases the Layer 0 sentinel.
var ErrLeaseLost = producercontract.ErrLeaseLost

// ErrSettleLockTimeout aliases the Layer 0 sentinel.
var ErrSettleLockTimeout = producercontract.ErrSettleLockTimeout

// Activation aliases the Layer 0 contract definition.
type Activation = producercontract.Activation

// SettleResult aliases the Layer 0 contract definition.
type SettleResult = producercontract.SettleResult

// Stats aliases the Layer 0 contract definition.
type Stats = producercontract.Stats

// Store aliases the Layer 0 contract port.
type Store = producercontract.Store
