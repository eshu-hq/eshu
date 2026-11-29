// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// maintenanceReopenOwedDomains are the relationship domains whose replays the
// owed set carries, in lock-order rule L2 (#11728): every owed writer sends
// deployment_mapping before code_import_repo_edge, the reopen transaction's
// domain order.
var maintenanceReopenOwedDomains = []string{"deployment_mapping", "code_import_repo_edge"}

// recordMaintenanceReopenOwed is the root implementation of
// backfill.Store.RecordReopenOwed (#11728 F2). It inserts one owed row per
// partition for each relationship domain, in domain order, with partitions
// already sorted by (scope_id, generation_id) by the engine. The statement is
// insertMaintenanceReopenOwedQuery: ON CONFLICT DO NOTHING keeps the oldest
// owed_since, and the join through scope_generations drops a generation
// retention already deleted. It only inserts, so it never deletes or locks
// an existing owed row (lock-order rule L4). The database is the engine's
// autocommit handle before the fan-in (site A) or an evidence batch
// transaction (site B).
//
// An owed row for a partition with no succeeded item of the domain is
// harmless: the reopen wave clears an owed row that lists no succeeded item.
func (s IngestionStore) recordMaintenanceReopenOwed(
	ctx context.Context,
	database db.ExecQueryer,
	partitions []backfill.ScopeGenerationPartition,
) error {
	if len(partitions) == 0 {
		return nil
	}
	scopes, generations := partitionColumns(partitions)
	now := s.now()
	for _, domain := range maintenanceReopenOwedDomains {
		if _, err := database.ExecContext(ctx, insertMaintenanceReopenOwedQuery, domain, scopes, generations, now); err != nil {
			return fmt.Errorf("record %s maintenance reopen owed rows: %w", domain, err)
		}
	}
	return nil
}
