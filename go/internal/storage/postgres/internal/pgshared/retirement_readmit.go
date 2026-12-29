// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// StampRetirementReadmitted stamps readmitted_at on a complete tombstone
// row, re-admitting the repository as a fresh first generation. It
// reports whether this call won the stamp: two concurrent re-admitting
// commits serialize on the row and only one stamps it. The caller issues it
// inside the admitting commit transaction, so a rollback undoes both.
func StampRetirementReadmitted(ctx context.Context, database db.ExecQueryer, retirementID string, now time.Time) (bool, error) {
	const stamp = `UPDATE repository_retirements SET readmitted_at = $2, updated_at = $2
		WHERE retirement_id = $1 AND readmitted_at IS NULL AND state = 'complete'`
	result, err := database.ExecContext(ctx, stamp, retirementID, now.UTC())
	if err != nil {
		return false, fmt.Errorf("stamp retirement readmission: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("stamp retirement readmission rows: %w", err)
	}
	return affected == 1, nil
}
