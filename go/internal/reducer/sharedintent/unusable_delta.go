// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"

const UnusableDeltaScopeReason = contractintent.UnusableDeltaScopeReason

type UnusableDeltaScopeError = contractintent.UnusableDeltaScopeError

var (
	NewUnusableDeltaScopeRowError      = contractintent.NewUnusableDeltaScopeRowError
	NewUnusableDeltaScopeBatchError    = contractintent.NewUnusableDeltaScopeBatchError
	IsUnusableDeltaScopeError          = contractintent.IsUnusableDeltaScopeError
	RowHasUsableDeltaScope             = contractintent.RowHasUsableDeltaScope
	RowHasUnusableDeltaScope           = contractintent.RowHasUnusableDeltaScope
	SplitUnusableDeltaScopeRows        = contractintent.SplitUnusableDeltaScopeRows
	UnroutableRowForUnusableDeltaScope = contractintent.UnroutableRowForUnusableDeltaScope
)
