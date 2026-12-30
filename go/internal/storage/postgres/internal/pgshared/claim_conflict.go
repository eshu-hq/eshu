// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// ClaimConflictClass returns the failure_class for a retryable claim
// conflict, or "" when err is nil or not a deadlock/serialization failure.
// The projector claim loop and the reducer waiting narrow bound both
// classify claim conflicts through this one mapping (Wave 1A-L3, #13538),
// so it lives in this leaf instead of either queue package.
func ClaimConflictClass(err error) string {
	var pgErr *pgconn.PgError
	if err == nil || !errors.As(err, &pgErr) {
		return ""
	}
	switch pgErr.Code {
	case "40P01":
		return "deadlock"
	case "40001":
		return "serialization_failure"
	default:
		return ""
	}
}
