// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// partitionShadowFK is one outbound foreign key the shadow parent carries.
type partitionShadowFK struct {
	name      string
	column    string
	reference string
}

// partitionShadowFKs returns both outbound shadow foreign keys against the
// live parents: scope and generation, both ON DELETE CASCADE.
func partitionShadowFKs(target partitionShadowTarget) []partitionShadowFK {
	live := array.QuoteIdentifier(target.liveSchema)
	return []partitionShadowFK{
		{"fact_records_scope_id_fkey", "scope_id", live + "." + array.QuoteIdentifier("ingestion_scopes") + " (" + array.QuoteIdentifier("scope_id") + ")"},
		{"fact_records_generation_id_fkey", "generation_id", live + "." + array.QuoteIdentifier("scope_generations") + " (" + array.QuoteIdentifier("generation_id") + ")"},
	}
}

// runValidateFKsUnit validates both outbound shadow foreign keys after the
// delta drain reports zero pending deltas. A validation that still hits
// 23503 (a parent deleted by a concurrent in-flight transaction whose
// delete deltas have not drained yet) rolls back and routes to delta_drain
// for another drain-and-validate cycle instead of wedging. A missing FK
// fails closed: Phase 2 must add both NOT VALID before validation runs.
func (r *partitionBackfillRunner) runValidateFKsUnit(ctx context.Context, report *Report) (bool, string, error) {
	tx, err := r.beginner.Begin(ctx)
	if err != nil {
		return false, "", fmt.Errorf("begin fact_records partition foreign key validation: %w", err)
	}
	progress, err := loadAndLockPartitionProgress(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		return false, "", err
	}
	if progress.phase != factRecordsPartitionPhaseValidateFKs {
		_ = tx.Rollback()
		return false, progress.phase, nil
	}
	parent := r.target.qualifiedParent()
	for _, fk := range partitionShadowFKs(r.target) {
		validated, exists, err := partitionFKState(ctx, tx, r.target, fk.name)
		if err != nil {
			_ = tx.Rollback()
			return false, "", err
		}
		if !exists {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("shadow foreign key %q is missing: Phase 2 must add both outbound FKs NOT VALID before validation", fk.name)
		}
		if validated {
			continue
		}
		// Whole-table VALIDATE CONSTRAINT scans can exceed the 60s lock-session
		// page statement_timeout at scale (#12922); clear statement_timeout for
		// this transaction while keeping pass-context cancellation active.
		if _, err := tx.ExecContext(ctx, "SET LOCAL statement_timeout = 0"); err != nil {
			_ = tx.Rollback()
			return false, "", fmt.Errorf("clear statement_timeout for validate shadow foreign key %q: %w", fk.name, err)
		}
		validate := "ALTER TABLE " + parent + " VALIDATE CONSTRAINT " + array.QuoteIdentifier(fk.name)
		if _, err := tx.ExecContext(ctx, validate); err != nil {
			_ = tx.Rollback()
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				if ferr := flipPartitionPhase(ctx, r.beginner, factRecordsPartitionPhaseDeltaDrain); ferr != nil {
					return false, "", ferr
				}
				r.config.Logger.Info("fact_records partition backfill: foreign key validation hit 23503, draining for another cycle",
					"foreign_key", fk.name)
				return false, factRecordsPartitionPhaseDeltaDrain, nil
			}
			return false, "", fmt.Errorf("validate shadow foreign key %q: %w", fk.name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, factRecordsPartitionPhaseVerify); err != nil {
		_ = tx.Rollback()
		return false, "", fmt.Errorf("advance partition backfill to verify: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, "", fmt.Errorf("commit partition backfill phase advance to verify: %w", err)
	}
	r.config.Logger.Info("fact_records partition backfill: foreign keys validated, entering verify")
	return false, factRecordsPartitionPhaseVerify, nil
}

// flipPartitionPhase moves the progress row to phase in a fresh short
// transaction. Callers use it after rolling back an aborted transaction
// (a 23503 validation failure poisons its own transaction), so the flip
// cannot share the caller's transaction.
func flipPartitionPhase(ctx context.Context, beginner db.Beginner, phase string) error {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin fact_records partition phase flip to %s: %w", phase, err)
	}
	if _, err := loadAndLockPartitionProgress(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, advancePartitionProgressPhaseSQL, ReadyMarker, phase); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("flip partition backfill to %s: %w", phase, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit partition backfill phase flip to %s: %w", phase, err)
	}
	return nil
}

// partitionFKState reports whether FK conname exists on the shadow parent
// and whether it is validated.
func partitionFKState(ctx context.Context, tx db.Transaction, target partitionShadowTarget, name string) (validated, exists bool, err error) {
	rows, err := tx.QueryContext(ctx, partitionFKExistsSQL, target.shadowSchema+"."+target.parent, name)
	if err != nil {
		return false, false, fmt.Errorf("probe shadow foreign key %q: %w", name, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return false, false, fmt.Errorf("probe shadow foreign key %q: %w", name, err)
		}
		return false, false, nil
	}
	if err := rows.Scan(&validated); err != nil {
		return false, false, fmt.Errorf("scan shadow foreign key %q: %w", name, err)
	}
	if err := rows.Err(); err != nil {
		return false, false, fmt.Errorf("iterate shadow foreign key %q: %w", name, err)
	}
	return validated, true, nil
}
