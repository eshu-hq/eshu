// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type acceptanceStoreErrorDB struct{}

func (database *acceptanceStoreErrorDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, fmt.Errorf("ExecContext not implemented in test stub")
}

func (database *acceptanceStoreErrorDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return nil, fmt.Errorf("boom")
}
