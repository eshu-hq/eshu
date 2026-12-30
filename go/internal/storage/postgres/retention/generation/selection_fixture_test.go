// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"context"
	"database/sql"
	"testing"
)

// seedRetentionSelectionLiveWork gives generationID one running fact_work_items
// row, which the candidate query's live_work CTE must exclude it for.
func seedRetentionSelectionLiveWork(t *testing.T, ctx context.Context, database *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'domain', 'running', now(), now())`,
		generationID+"-work", scopeID, generationID,
	); err != nil {
		t.Fatalf("seed live work for %s: %v", generationID, err)
	}
}
