// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package indexretention

// SetAfterBatch installs a hook that runs after each batch of the budget, so
// external live tests can cancel or race a drain between two batches.
func SetAfterBatch(budget *Budget, hook func()) { budget.afterBatch = hook }

// SetBeforeInvalidate installs a hook that runs inside each mutating batch
// transaction after its page delete and before its cache invalidation, so an
// external live test can park a batch while it still holds the generation
// row and its deleted rows.
func SetBeforeInvalidate(budget *Budget, hook func()) { budget.beforeInvalidate = hook }
