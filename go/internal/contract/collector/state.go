// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"database/sql"
)

// CommitExecutor is the statement surface a GenerationStateWriter receives. It
// is the open commit transaction of the generation, so a write through it
// commits or rolls back with the generation and never outlives it.
type CommitExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// GenerationStateWriter persists collector-owned state for one generation in
// the generation's own commit transaction.
type GenerationStateWriter func(context.Context, CommitExecutor) error
