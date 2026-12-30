// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"fmt"
	"regexp"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// GoReachabilityScopePrefix is the scope-id prefix a derived
// go-reachability scope carries instead of its parent repository id in
// its partition key. The full derived id is this prefix followed by the
// repository id; every selection compares for equality on that built id.
const GoReachabilityScopePrefix = "go-reachability://"

// CanonicalGoRepositoryIDPattern matches exactly the canonical repository
// ID form accepted for go-reachability scopes: the "repository:r_" prefix
// followed by 8 lowercase hexadecimal digits.
var CanonicalGoRepositoryIDPattern = regexp.MustCompile(`^repository:r_[0-9a-f]{8}$`)

// QueryTerminalMatchCount runs a terminal statement (a WITH done/marked
// chain ending in SELECT (SELECT count(*) FROM ...)) and reports the
// main-table match count.
func QueryTerminalMatchCount(
	ctx context.Context,
	database db.ExecQueryer,
	op string,
	query string,
	args ...any,
) (int64, error) {
	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	defer func() { _ = rows.Close() }()
	var matched int64
	if rows.Next() {
		if err := rows.Scan(&matched); err != nil {
			return 0, fmt.Errorf("%s: scan match count: %w", op, err)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("%s: %w", op, err)
	}
	return matched, nil
}

// ScanSingleCount scans one count row for the given scopes.
func ScanSingleCount(ctx context.Context, tx db.Transaction, query string, scopeIDs []string) (int64, error) {
	rows, err := tx.QueryContext(ctx, query, scopeIDs)
	if err != nil {
		return 0, fmt.Errorf("retirement fence count: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, fmt.Errorf("retirement fence count read: %w", err)
		}
		return 0, fmt.Errorf("retirement fence count: no row returned")
	}
	var count int64
	if err := rows.Scan(&count); err != nil {
		return 0, fmt.Errorf("retirement fence count scan: %w", err)
	}
	return count, rows.Err()
}
