// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"

// UnusableDeltaScopeReason marks rows whose delta scope cannot be qualified.
const UnusableDeltaScopeReason = contractintent.UnusableDeltaScopeReason

// UnusableDeltaScopeError is a typed error for rows with an unusable delta scope.
type UnusableDeltaScopeError = contractintent.UnusableDeltaScopeError

var (
	// NewUnusableDeltaScopeRowError builds an unusable-delta-scope error for one row.
	NewUnusableDeltaScopeRowError = contractintent.NewUnusableDeltaScopeRowError
	// NewUnusableDeltaScopeBatchError builds an unusable-delta-scope error for one batch.
	NewUnusableDeltaScopeBatchError = contractintent.NewUnusableDeltaScopeBatchError
	// IsUnusableDeltaScopeError reports whether err is an unusable-delta-scope error.
	IsUnusableDeltaScopeError = contractintent.IsUnusableDeltaScopeError
	// RowHasUsableDeltaScope reports whether a row carries a usable delta scope.
	RowHasUsableDeltaScope = contractintent.RowHasUsableDeltaScope
	// RowHasUnusableDeltaScope reports whether a row carries an unusable delta scope.
	RowHasUnusableDeltaScope = contractintent.RowHasUnusableDeltaScope
	// SplitUnusableDeltaScopeRows splits rows into usable and unusable delta scopes.
	SplitUnusableDeltaScopeRows = contractintent.SplitUnusableDeltaScopeRows
	// UnroutableRowForUnusableDeltaScope builds the unroutable row for an unusable delta scope.
	UnroutableRowForUnusableDeltaScope = contractintent.UnroutableRowForUnusableDeltaScope
)
