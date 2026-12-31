// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
)

type resetQueryer struct {
	db.Transaction
}

func (q resetQueryer) QueryContext(ctx context.Context, query string, args ...any) (reset.Rows, error) {
	return q.Transaction.QueryContext(ctx, query, args...)
}
