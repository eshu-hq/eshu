// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// DefaultSecurityAlertKeyBackfillBatchesPerPass bounds how many keyset-paged
	// write transactions one backfill pass commits before yielding leadership.
	DefaultSecurityAlertKeyBackfillBatchesPerPass = 25
	// DefaultSecurityAlertKeyBackfillPageSize bounds how many missing facts one
	// page transaction loads and refreshes.
	DefaultSecurityAlertKeyBackfillPageSize = 500
	// DefaultSecurityAlertKeyBackfillPassBudget bounds one backfill pass in wall
	// clock time, mirroring supportsBackfillPassBudget (#12012).
	DefaultSecurityAlertKeyBackfillPassBudget = time.Minute
)

// SecurityAlertReconciliationKeyBackfill rebuilds missing
// security_alert_reconciliation_keys rows directly from the two partial-indexed
// security-alert fact surfaces (security_alert.repository_alert and
// reducer_package_consumption_correlation) without scanning content/file rows
// in fact_records (#12012).
//
// Each batch runs in its own short keyset-paged transaction (ORDER BY fact_id
// ASC) bounded by batchesPerPass, pageSize, and PassBudget. Provably keyless
// facts (for example an alert row with an empty payload `{}`) derive zero
// sidecar rows, advance the cursor without consuming the write-batch budget,
// and never cause an infinite loop.
type SecurityAlertReconciliationKeyBackfill struct {
	PassBudget time.Duration
	Now        func() time.Time
}

// selectMissingSecurityAlertFactIDsSQL finds up to $2 active security-alert or
// package-consumption fact IDs after keyset cursor $1 that have no row in
// security_alert_reconciliation_keys. Each UNION ALL arm matches an existing
// partial index on fact_records (fact_records_security_alert_cve_id_idx and
// fact_records_supply_chain_impact_payload_scope_id_idx /
// fact_records_supply_chain_impact_repo_scope_probe_idx /
// fact_records_package_correlations_v2_package_lookup_idx) and projects only
// index-resident columns so PostgreSQL executes Index Only Scans with zero
// fact_records sequential scans (#12012).
const selectMissingSecurityAlertFactIDsSQL = `
SELECT candidate.fact_id
FROM (
    SELECT fact.fact_id
    FROM fact_records AS fact
    WHERE fact.fact_kind = 'security_alert.repository_alert'
      AND fact.is_tombstone = FALSE
      AND fact.fact_id > $1
      AND NOT EXISTS (
          SELECT 1 FROM security_alert_reconciliation_keys AS keys
          WHERE keys.fact_id = fact.fact_id
            AND keys.scope_id = fact.scope_id
            AND keys.generation_id = fact.generation_id
      )
    UNION ALL
    SELECT fact.fact_id
    FROM fact_records AS fact
    WHERE fact.fact_kind IN (
        'reducer_package_ownership_correlation',
        'reducer_package_consumption_correlation',
        'reducer_package_publication_correlation'
    )
      AND fact.fact_kind = 'reducer_package_consumption_correlation'
      AND fact.is_tombstone = FALSE
      AND fact.fact_id > $1
      AND NOT EXISTS (
          SELECT 1 FROM security_alert_reconciliation_keys AS keys
          WHERE keys.fact_id = fact.fact_id
            AND keys.scope_id = fact.scope_id
            AND keys.generation_id = fact.generation_id
      )
) AS candidate
ORDER BY candidate.fact_id ASC
LIMIT $2
`

// loadSecurityAlertFactsByIDsSQL fetches the bounded page of missing facts via
// fact_records_pkey so payload decoding touches only the missing rows.
const loadSecurityAlertFactsByIDsSQL = `
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
WHERE fact.fact_id = ANY($1::text[])
ORDER BY fact.fact_id ASC
`

// Run rebuilds at most batchesPerPass write transactions of up to pageSize
// missing security-alert / package-consumption facts within PassBudget. It
// returns completed=true only when keyset scanning reaches the end of fact_id
// space with no remaining keyable facts.
func (b SecurityAlertReconciliationKeyBackfill) Run(
	ctx context.Context,
	database db.ExecQueryer,
	batchesPerPass, pageSize int,
) (completed bool, err error) {
	if batchesPerPass <= 0 {
		batchesPerPass = DefaultSecurityAlertKeyBackfillBatchesPerPass
	}
	if pageSize <= 0 {
		pageSize = DefaultSecurityAlertKeyBackfillPageSize
	}
	passBudget := b.PassBudget
	if passBudget <= 0 {
		passBudget = DefaultSecurityAlertKeyBackfillPassBudget
	}
	nowFn := b.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	beginner, ok := database.(db.Beginner)
	if !ok {
		return false, fmt.Errorf("security alert reconciliation key backfill requires a transaction beginner")
	}

	deadline := nowFn().Add(passBudget)
	cursor := ""
	batchesWritten := 0
	var factsRefreshed, keysWritten, keylessSkipped int64

	for batchesWritten < batchesPerPass && nowFn().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return false, fmt.Errorf("begin security alert key backfill page: %w", err)
		}
		ids, err := loadMissingSecurityAlertFactIDs(ctx, tx, cursor, pageSize)
		if err != nil {
			_ = tx.Rollback()
			return false, err
		}
		if len(ids) == 0 {
			_ = tx.Rollback()
			if factsRefreshed > 0 || keylessSkipped > 0 {
				log.Printf("event_name=security_alert_keys.backfill.pass completed=true batches=%d facts=%d key_rows=%d keyless_skipped=%d",
					batchesWritten, factsRefreshed, keysWritten, keylessSkipped)
			}
			return true, nil
		}
		page, err := loadSecurityAlertFactsByIDs(ctx, tx, ids)
		if err != nil {
			_ = tx.Rollback()
			return false, err
		}
		derivedKeys := len(securityAlertReconciliationKeyRows(page))
		if derivedKeys > 0 {
			if err := refreshSecurityAlertReconciliationKeys(ctx, tx, page); err != nil {
				_ = tx.Rollback()
				return false, err
			}
			if err := tx.Commit(); err != nil {
				return false, fmt.Errorf("commit security alert key backfill page: %w", err)
			}
			batchesWritten++
			factsRefreshed += int64(len(page))
			keysWritten += int64(derivedKeys)
		} else {
			// Every row in this page is provably keyless (for example payload `{}`):
			// advance the cursor without burning write-batch budget so keyless facts
			// can never cause an infinite backfill loop.
			_ = tx.Rollback()
			keylessSkipped += int64(len(page))
		}
		cursor = ids[len(ids)-1]
		if len(ids) < pageSize {
			log.Printf("event_name=security_alert_keys.backfill.pass completed=true batches=%d facts=%d key_rows=%d keyless_skipped=%d",
				batchesWritten, factsRefreshed, keysWritten, keylessSkipped)
			return true, nil
		}
	}
	log.Printf("event_name=security_alert_keys.backfill.pass completed=false batches=%d facts=%d key_rows=%d keyless_skipped=%d",
		batchesWritten, factsRefreshed, keysWritten, keylessSkipped)
	return false, nil
}

func loadMissingSecurityAlertFactIDs(
	ctx context.Context,
	queryer db.Queryer,
	cursor string,
	limit int,
) ([]string, error) {
	rows, err := queryer.QueryContext(ctx, selectMissingSecurityAlertFactIDsSQL, cursor, limit)
	if err != nil {
		return nil, fmt.Errorf("select missing security alert fact ids: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan missing security alert fact id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func loadSecurityAlertFactsByIDs(
	ctx context.Context,
	queryer db.Queryer,
	ids []string,
) ([]facts.Envelope, error) {
	return loadFactEnvelopesByIDs(ctx, queryer, ids, "security alert")
}

func loadFactEnvelopesByIDs(
	ctx context.Context,
	queryer db.Queryer,
	ids []string,
	label string,
) ([]facts.Envelope, error) {
	rows, err := queryer.QueryContext(ctx, loadSecurityAlertFactsByIDsSQL, array.StringArray(ids))
	if err != nil {
		return nil, fmt.Errorf("load missing %s facts by id: %w", label, err)
	}
	defer func() { _ = rows.Close() }()
	page := make([]facts.Envelope, 0, len(ids))
	for rows.Next() {
		envelope, err := backfill.ScanFactEnvelope(rows)
		if err != nil {
			return nil, fmt.Errorf("scan missing %s fact: %w", label, err)
		}
		page = append(page, envelope)
	}
	return page, rows.Err()
}

// SecurityAlertReconciliationKeyBackfillReport summarizes one bounded pass of
// the production security-alert reconciliation key backfill runner (#12012).
type SecurityAlertReconciliationKeyBackfillReport struct {
	Ready            bool
	AlreadyReady     bool
	Completed        bool
	OrphansFound     int64
	OrphansDeleted   int64
	OrphansRemaining int64
	MarkedReady      bool
}

type securityAlertReconciliationKeyBackfillSteps struct {
	isReady      func(context.Context) (bool, error)
	runBackfill  func(context.Context, int, int) (bool, error)
	orphanCensus func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error)
	cleanOrphans func(context.Context, string, string) (int64, error)
	markReady    func(context.Context) error
}

// RunSecurityAlertReconciliationKeyBackfillPass executes one bounded pass of
// the #12012 security-alert reconciliation key backfill:
//  1. If the ready marker is already present, return immediately without rescanning.
//  2. Run one bounded SecurityAlertReconciliationKeyBackfill.Run pass over the
//     two partial-indexed security-alert fact kinds within batchesPerPass,
//     pageSize, and passBudget (default 1m).
//  3. Only when completed==true, run the security_alert_reconciliation_keys
//     orphan census, clean any reported orphan generations, and re-verify.
//  4. Stamp MarkSecurityAlertReconciliationKeysReady ONLY when completed==true
//     AND verified remaining orphan rows == 0.
func RunSecurityAlertReconciliationKeyBackfillPass(
	ctx context.Context,
	database db.ExecQueryer,
	batchesPerPass, pageSize int,
	passBudget time.Duration,
) (SecurityAlertReconciliationKeyBackfillReport, error) {
	if database == nil {
		return SecurityAlertReconciliationKeyBackfillReport{}, fmt.Errorf("security alert reconciliation key backfill requires a database")
	}
	backfillRunner := SecurityAlertReconciliationKeyBackfill{PassBudget: passBudget}
	return runSecurityAlertReconciliationKeyBackfillPass(ctx, securityAlertReconciliationKeyBackfillSteps{
		isReady: func(ctx context.Context) (bool, error) {
			return SecurityAlertReconciliationKeysReady(ctx, database)
		},
		runBackfill: func(ctx context.Context, batches, page int) (bool, error) {
			return backfillRunner.Run(ctx, database, batches, page)
		},
		orphanCensus: func(ctx context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			return SecurityAlertReconciliationKeyOrphanCensus(ctx, database)
		},
		cleanOrphans: func(ctx context.Context, scopeID, generationID string) (int64, error) {
			return CleanSecurityAlertReconciliationKeyOrphans(ctx, database, scopeID, generationID)
		},
		markReady: func(ctx context.Context) error {
			return MarkSecurityAlertReconciliationKeysReady(ctx, database)
		},
	}, batchesPerPass, pageSize)
}

func runSecurityAlertReconciliationKeyBackfillPass(
	ctx context.Context,
	steps securityAlertReconciliationKeyBackfillSteps,
	batchesPerPass, pageSize int,
) (SecurityAlertReconciliationKeyBackfillReport, error) {
	ready, err := steps.isReady(ctx)
	if err != nil {
		return SecurityAlertReconciliationKeyBackfillReport{}, err
	}
	if ready {
		return SecurityAlertReconciliationKeyBackfillReport{
			Ready:        true,
			AlreadyReady: true,
			Completed:    true,
		}, nil
	}

	completed, err := steps.runBackfill(ctx, batchesPerPass, pageSize)
	if err != nil {
		return SecurityAlertReconciliationKeyBackfillReport{}, err
	}
	if !completed {
		return SecurityAlertReconciliationKeyBackfillReport{
			Ready:     false,
			Completed: false,
		}, nil
	}

	orphans, err := steps.orphanCensus(ctx)
	if err != nil {
		return SecurityAlertReconciliationKeyBackfillReport{Completed: true}, err
	}
	var orphansFound int64
	for _, group := range orphans {
		orphansFound += group.OrphanRows
	}
	var orphansDeleted, orphansRemaining int64
	if orphansFound > 0 {
		for _, group := range orphans {
			deleted, cleanErr := steps.cleanOrphans(ctx, group.ScopeID, group.GenerationID)
			if cleanErr != nil {
				return SecurityAlertReconciliationKeyBackfillReport{
					Completed:    true,
					OrphansFound: orphansFound,
				}, cleanErr
			}
			orphansDeleted += deleted
		}
		after, recheckErr := steps.orphanCensus(ctx)
		if recheckErr != nil {
			return SecurityAlertReconciliationKeyBackfillReport{
				Completed:      true,
				OrphansFound:   orphansFound,
				OrphansDeleted: orphansDeleted,
			}, recheckErr
		}
		for _, group := range after {
			orphansRemaining += group.OrphanRows
		}
		if orphansRemaining > 0 {
			return SecurityAlertReconciliationKeyBackfillReport{
				Ready:            false,
				Completed:        true,
				OrphansFound:     orphansFound,
				OrphansDeleted:   orphansDeleted,
				OrphansRemaining: orphansRemaining,
			}, nil
		}
	}

	if err := steps.markReady(ctx); err != nil {
		return SecurityAlertReconciliationKeyBackfillReport{
			Completed:      true,
			OrphansFound:   orphansFound,
			OrphansDeleted: orphansDeleted,
		}, err
	}
	return SecurityAlertReconciliationKeyBackfillReport{
		Ready:            true,
		Completed:        true,
		OrphansFound:     orphansFound,
		OrphansDeleted:   orphansDeleted,
		OrphansRemaining: 0,
		MarkedReady:      true,
	}, nil
}
