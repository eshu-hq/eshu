// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import obligationcontract "github.com/eshu-hq/eshu/go/internal/contract/maint/obligation"

// ErrLeaseLost aliases the Layer 0 sentinel.
var ErrLeaseLost = obligationcontract.ErrLeaseLost

// ErrFinalizeLockTimeout aliases the Layer 0 sentinel.
var ErrFinalizeLockTimeout = obligationcontract.ErrFinalizeLockTimeout

// ErrInapplicable aliases the Layer 0 sentinel.
var ErrInapplicable = obligationcontract.ErrInapplicable

// ErrCatalogChanged aliases the Layer 0 sentinel.
var ErrCatalogChanged = obligationcontract.ErrCatalogChanged

// ErrFactLoadBudgetExceeded aliases the Layer 0 sentinel.
var ErrFactLoadBudgetExceeded = obligationcontract.ErrFactLoadBudgetExceeded

// HoldError aliases the Layer 0 contract definition.
type HoldError = obligationcontract.HoldError

// Hold reason constants aliasing the Layer 0 definitions.
const (
	HoldCatalogChanged         = obligationcontract.HoldCatalogChanged
	HoldNoMemoBaseline         = obligationcontract.HoldNoMemoBaseline
	HoldClosureTooDeep         = obligationcontract.HoldClosureTooDeep
	HoldFactLoadBudgetExceeded = obligationcontract.HoldFactLoadBudgetExceeded
)

// Default bounds aliasing the Layer 0 definitions.
const (
	DefaultActivationLease        = obligationcontract.DefaultActivationLease
	DefaultActivationPollInterval = obligationcontract.DefaultActivationPollInterval
	DefaultActivationWorkers      = obligationcontract.DefaultActivationWorkers
)

// Obligation aliases the Layer 0 contract definition.
type Obligation = obligationcontract.Obligation

// FinalizeResult aliases the Layer 0 contract definition.
type FinalizeResult = obligationcontract.FinalizeResult

// CatchUpPage aliases the Layer 0 contract definition.
type CatchUpPage = obligationcontract.CatchUpPage

// Stats aliases the Layer 0 contract definition.
type Stats = obligationcontract.Stats

// Store aliases the Layer 0 contract port.
type Store = obligationcontract.Store

// Maintainer aliases the Layer 0 contract port.
type Maintainer = obligationcontract.Maintainer

// HoldReasons aliases the Layer 0 closed reason set.
var HoldReasons = obligationcontract.HoldReasons

// Hold aliases the Layer 0 hold constructor.
var Hold = obligationcontract.Hold
