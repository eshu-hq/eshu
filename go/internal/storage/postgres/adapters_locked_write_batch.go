// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ExecLockedWriteBatch implements db.LockedWriteBatcher over one pooled pgx
// connection by delegating to pgshared.SQLDB.
func (database SQLDB) ExecLockedWriteBatch(ctx context.Context, batch db.LockedWriteBatch) (db.LockedWriteResult, error) {
	return pgshared.SQLDB{DB: database.DB}.ExecLockedWriteBatch(ctx, batch)
}
