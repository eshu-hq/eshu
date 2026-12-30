// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"

	reducerrootcontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

// RepoDependencyAcceptanceUnitGateKey aliases the Layer 0 gate key.
type RepoDependencyAcceptanceUnitGateKey = reducerrootcontract.RepoDependencyAcceptanceUnitGateKey

// RepoDependencyAcceptanceUnitGate serializes only conflicting replacement
// work for one source repository while leaving distinct repositories parallel.
// The callback receives a transaction-bound intent reader so completion commits
// with the Postgres lock that guards the graph replacement.
type RepoDependencyAcceptanceUnitGate interface {
	WithAcceptanceUnit(
		ctx context.Context,
		key RepoDependencyAcceptanceUnitGateKey,
		fn func(context.Context, RepoDependencyProjectionIntentReader) error,
	) (bool, error)
}
