// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wait

import (
	"testing"

	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReadinessWaitStoreSatisfiesLayer0Ledger(t *testing.T) {
	t.Parallel()

	var _ crossscopecontract.ReadinessWaitLedger[reducercontract.Domain] = Store{}
}
