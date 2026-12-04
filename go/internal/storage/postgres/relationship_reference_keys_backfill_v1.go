// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// DefaultRelationshipReferenceKeyBackfillBatchesPerPass bounds how many
	// bounded pages one backfill pass executes before yielding leadership.
	DefaultRelationshipReferenceKeyBackfillBatchesPerPass = 25
	// DefaultRelationshipReferenceKeyBackfillPageSize bounds rows per page.
	DefaultRelationshipReferenceKeyBackfillPageSize = 500
	// DefaultRelationshipReferenceKeyBackfillPassBudget bounds one leadership
	// pass in wall clock time (#12019).
	DefaultRelationshipReferenceKeyBackfillPassBudget = time.Minute
)

// RelationshipReferenceCandidateKeysReady forwards to the backfill readiness probe.
func RelationshipReferenceCandidateKeysReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	return backfill.RelationshipReferenceCandidateKeysReady(ctx, queryer)
}

// MarkRelationshipReferenceCandidateKeysReady forwards to the backfill marker writer.
func MarkRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	return backfill.MarkRelationshipReferenceCandidateKeysReady(ctx, database)
}

// RevokeRelationshipReferenceCandidateKeysReady forwards to the backfill marker deleter.
func RevokeRelationshipReferenceCandidateKeysReady(ctx context.Context, database db.ExecQueryer) error {
	return backfill.RevokeRelationshipReferenceCandidateKeysReady(ctx, database)
}

// RelationshipReferenceCandidateKeyBackfillState preserves resumable cursors
// across bounded leadership passes on the same leader replica (#12019).
type RelationshipReferenceCandidateKeyBackfillState struct {
	Pass1Done           bool
	Pass1Cursor         string
	Pass2Done           bool
	Pass2ScopeID        string
	Pass2GenerationID   string
	Pass2FactObservedAt time.Time
	Pass2FactID         string
	Pass2CursorSet      bool
	Pass2SawMissing     bool
	Pass3Done           bool
	Pass3Verifying      bool
	Pass3ScopeID        string
	Pass3GenerationID   string
	Pass3FactID         string
	Pass3CursorSet      bool
	Pass3SawOrphans     bool
}

// Reset clears all in-memory cursors so the next pass starts cleanly at Pass 1.
func (s *RelationshipReferenceCandidateKeyBackfillState) Reset() {
	if s == nil {
		return
	}
	*s = RelationshipReferenceCandidateKeyBackfillState{}
}

// RelationshipReferenceCandidateKeyBackfillReport summarizes one bounded pass
// of the #12019 four-pass resumable relationship_reference_candidate_keys runner.
type RelationshipReferenceCandidateKeyBackfillReport struct {
	Ready            bool
	AlreadyReady     bool
	Completed        bool
	MarkerRevoked    bool
	Pass1Upserted    int64
	Pass1Deleted     int64
	Pass2Upserted    int64
	OrphansFound     int64
	OrphansDeleted   int64
	OrphansRemaining int64
	MarkedReady      bool
}

// RunRelationshipReferenceCandidateKeyBackfillPass executes one bounded pass
// of the #12019 four-pass resumable relationship_reference_candidate_keys
// backfill:
//  1. Pass 1: upgrade keys_version < 2 -> 2 (deleting missing/tombstone/ineligible
//     pre-v2 rows; guarding upserts with WHERE EXISTS against live fact_records so
//     concurrent retention cannot resurrect orphans). Proceed only when 0 < 2 rows remain.
//  2. Pass 2: sweep active/latest partitions via fact_records_scope_generation_keyset_idx
//     for active rows missing a keys_version >= 2 row until a clean sweep sees 0 missing.
//  3. Pass 3: cursor-walk relationship_reference_candidate_keys_partition_idx in bounded
//     batches probing fact_records_pkey, deleting orphans and re-verifying 0 orphans.
//  4. Pass 4: stamp relationship_reference_candidate_keys_v2 ONLY when Pass 1 = 0 pre-v2,
//     Pass 2 = 0 missing active, and Pass 3 = 0 verified orphans.
func RunRelationshipReferenceCandidateKeyBackfillPass(
	ctx context.Context,
	database db.ExecQueryer,
	state *RelationshipReferenceCandidateKeyBackfillState,
	batchesPerPass, pageSize int,
	passBudget time.Duration,
) (RelationshipReferenceCandidateKeyBackfillReport, error) {
	if database == nil {
		return RelationshipReferenceCandidateKeyBackfillReport{}, fmt.Errorf("relationship reference candidate key backfill requires a database")
	}
	if batchesPerPass <= 0 {
		batchesPerPass = DefaultRelationshipReferenceKeyBackfillBatchesPerPass
	}
	if pageSize <= 0 {
		pageSize = DefaultRelationshipReferenceKeyBackfillPageSize
	}
	if passBudget <= 0 {
		passBudget = DefaultRelationshipReferenceKeyBackfillPassBudget
	}
	if state == nil {
		state = &RelationshipReferenceCandidateKeyBackfillState{}
	}

	var report RelationshipReferenceCandidateKeyBackfillReport
	ready, err := RelationshipReferenceCandidateKeysReady(ctx, database)
	if err != nil {
		return RelationshipReferenceCandidateKeyBackfillReport{}, err
	}
	if ready {
		hasLegacy, legacyErr := hasV0RelationshipReferenceKeys(ctx, database)
		if legacyErr != nil {
			return RelationshipReferenceCandidateKeyBackfillReport{}, fmt.Errorf("revalidate post-ready pre-v2 relationship reference keys: %w", legacyErr)
		}
		if !hasLegacy {
			return RelationshipReferenceCandidateKeyBackfillReport{
				Ready:        true,
				AlreadyReady: true,
				Completed:    true,
			}, nil
		}
		if revokeErr := RevokeRelationshipReferenceCandidateKeysReady(ctx, database); revokeErr != nil {
			return RelationshipReferenceCandidateKeyBackfillReport{}, revokeErr
		}
		state.Reset()
		report.MarkerRevoked = true
		slog.Default().WarnContext(
			ctx,
			"relationship reference candidate keys readiness marker revoked after pre-v2 residue detected",
			"event_name", "relationship_reference_candidate_keys.readiness_marker_revoked",
			"marker", backfill.RelationshipReferenceCandidateKeyBackfillMarker,
		)
	}
	beginner, ok := database.(db.Beginner)
	if !ok {
		return report, fmt.Errorf("relationship reference candidate key backfill requires a transaction beginner")
	}

	deadline := time.Now().Add(passBudget)
	batchesUsed := 0

	if !state.Pass1Done {
		if err := runRelationshipReferenceKeyPass1(ctx, beginner, database, state, &report, &batchesUsed, batchesPerPass, pageSize, deadline); err != nil {
			return report, err
		}
		if !state.Pass1Done {
			return report, nil
		}
	}

	if !state.Pass2Done {
		if err := runRelationshipReferenceKeyPass2(ctx, beginner, database, state, &report, &batchesUsed, batchesPerPass, pageSize, deadline); err != nil {
			return report, err
		}
		if !state.Pass2Done {
			return report, nil
		}
	}

	if !state.Pass3Done {
		if err := runRelationshipReferenceKeyPass3(ctx, beginner, database, state, &report, &batchesUsed, batchesPerPass, pageSize, deadline); err != nil {
			return report, err
		}
		if !state.Pass3Done {
			return report, nil
		}
	}

	// Pass 4: final pre-v2 (keys_version < 2) guard before stamping ready marker (fail closed).
	hasV0, err := hasV0RelationshipReferenceKeys(ctx, database)
	if err != nil {
		return report, err
	}
	if hasV0 {
		state.Reset()
		return report, nil
	}
	if err := MarkRelationshipReferenceCandidateKeysReady(ctx, database); err != nil {
		return report, err
	}
	report.Ready = true
	report.Completed = true
	report.OrphansRemaining = 0
	report.MarkedReady = true
	return report, nil
}

func runRelationshipReferenceKeyPass1(
	ctx context.Context,
	beginner db.Beginner,
	database db.ExecQueryer,
	state *RelationshipReferenceCandidateKeyBackfillState,
	report *RelationshipReferenceCandidateKeyBackfillReport,
	batchesUsed *int,
	batchesPerPass, pageSize int,
	deadline time.Time,
) error {
	for *batchesUsed < batchesPerPass && time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin relationship reference key pass1 page: %w", err)
		}
		v0IDs, err := loadV0RelationshipReferenceFactIDs(ctx, tx, state.Pass1Cursor, pageSize)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if len(v0IDs) == 0 {
			_ = tx.Rollback()
			hasV0, checkErr := hasV0RelationshipReferenceKeys(ctx, database)
			if checkErr != nil {
				return checkErr
			}
			if hasV0 {
				state.Pass1Cursor = ""
				return nil
			}
			state.Pass1Done = true
			return nil
		}
		envelopes, err := loadFactEnvelopesByIDs(ctx, tx, v0IDs, "relationship reference")
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		byID := make(map[string]facts.Envelope, len(envelopes))
		for _, env := range envelopes {
			byID[env.FactID] = env
		}
		var deleteIDs []string
		var upsertRows []relationshipReferenceCandidateKeyRow
		for _, id := range v0IDs {
			env, found := byID[id]
			if !found || env.IsTombstone || !relationshipReferenceFactKind(env.FactKind) {
				deleteIDs = append(deleteIDs, id)
				continue
			}
			row, ok, deriveErr := deriveRelationshipReferenceCandidateKeyRow(env)
			if deriveErr != nil {
				_ = tx.Rollback()
				return deriveErr
			}
			if !ok {
				deleteIDs = append(deleteIDs, id)
				continue
			}
			upsertRows = append(upsertRows, row)
		}
		if len(deleteIDs) > 0 {
			res, delErr := tx.ExecContext(ctx, deleteV0RelationshipReferenceKeysSQL, array.StringArray(deleteIDs))
			if delErr != nil {
				_ = tx.Rollback()
				return fmt.Errorf("delete stale v0 relationship reference keys: %w", delErr)
			}
			if n, nErr := res.RowsAffected(); nErr == nil {
				report.Pass1Deleted += n
			}
		}
		if len(upsertRows) > 0 {
			upserted, upErr := upsertRelationshipReferenceCandidateKeysGuarded(ctx, tx, upsertRows)
			if upErr != nil {
				_ = tx.Rollback()
				return upErr
			}
			report.Pass1Upserted += upserted
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit relationship reference key pass1 page: %w", err)
		}
		*batchesUsed++
		state.Pass1Cursor = v0IDs[len(v0IDs)-1]
		if len(v0IDs) < pageSize {
			hasV0, checkErr := hasV0RelationshipReferenceKeys(ctx, database)
			if checkErr != nil {
				return checkErr
			}
			if !hasV0 {
				state.Pass1Done = true
				return nil
			}
			state.Pass1Cursor = ""
		}
	}
	return nil
}

func runRelationshipReferenceKeyPass2(
	ctx context.Context,
	beginner db.Beginner,
	database db.ExecQueryer,
	state *RelationshipReferenceCandidateKeyBackfillState,
	report *RelationshipReferenceCandidateKeyBackfillReport,
	batchesUsed *int,
	batchesPerPass, pageSize int,
	deadline time.Time,
) error {
	for *batchesUsed < batchesPerPass && time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		partitions, err := loadRelationshipReferenceKeyBackfillPartitions(ctx, database)
		if err != nil {
			return err
		}
		for _, p := range partitions {
			if err := ctx.Err(); err != nil {
				return err
			}
			if *batchesUsed >= batchesPerPass || !time.Now().Before(deadline) {
				return nil
			}
			if state.Pass2ScopeID != "" && p.ScopeID < state.Pass2ScopeID {
				continue
			}
			if state.Pass2ScopeID != p.ScopeID || state.Pass2GenerationID != p.GenerationID {
				state.Pass2ScopeID = p.ScopeID
				state.Pass2GenerationID = p.GenerationID
				state.Pass2FactObservedAt = time.Time{}
				state.Pass2FactID = ""
				state.Pass2CursorSet = false
			}
			for *batchesUsed < batchesPerPass && time.Now().Before(deadline) {
				if err := ctx.Err(); err != nil {
					return err
				}
				tx, err := beginner.Begin(ctx)
				if err != nil {
					return fmt.Errorf("begin relationship reference key pass2 page: %w", err)
				}
				page, err := loadMissingRelationshipReferenceFactsPage(
					ctx, tx, p.ScopeID, p.GenerationID, state.Pass2CursorSet, state.Pass2FactObservedAt, state.Pass2FactID, pageSize,
				)
				if err != nil {
					_ = tx.Rollback()
					return err
				}
				if len(page) == 0 {
					_ = tx.Rollback()
					break
				}
				rows, err := relationshipReferenceCandidateKeyRowsStrict(page)
				if err != nil {
					_ = tx.Rollback()
					return err
				}
				upserted, err := upsertRelationshipReferenceCandidateKeysGuarded(ctx, tx, rows)
				if err != nil {
					_ = tx.Rollback()
					return err
				}
				if err := tx.Commit(); err != nil {
					return fmt.Errorf("commit relationship reference key pass2 page: %w", err)
				}
				*batchesUsed++
				report.Pass2Upserted += upserted
				state.Pass2SawMissing = true
				last := page[len(page)-1]
				state.Pass2FactObservedAt = last.ObservedAt
				state.Pass2FactID = last.FactID
				state.Pass2CursorSet = true
				if len(page) < pageSize {
					break
				}
			}
			if *batchesUsed >= batchesPerPass || !time.Now().Before(deadline) {
				return nil
			}
		}
		if state.Pass2SawMissing {
			// Full sweep wrote missing rows; reset cursor for a clean verification sweep.
			state.Pass2ScopeID = ""
			state.Pass2GenerationID = ""
			state.Pass2FactObservedAt = time.Time{}
			state.Pass2FactID = ""
			state.Pass2CursorSet = false
			state.Pass2SawMissing = false
			continue
		}
		state.Pass2Done = true
		return nil
	}
	return nil
}

func runRelationshipReferenceKeyPass3(
	ctx context.Context,
	beginner db.Beginner,
	database db.ExecQueryer,
	state *RelationshipReferenceCandidateKeyBackfillState,
	report *RelationshipReferenceCandidateKeyBackfillReport,
	batchesUsed *int,
	batchesPerPass, pageSize int,
	deadline time.Time,
) error {
	for *batchesUsed < batchesPerPass && time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, err := loadRelationshipReferenceKeyOrphanBatch(
			ctx, database, state.Pass3CursorSet, state.Pass3ScopeID, state.Pass3GenerationID, state.Pass3FactID, pageSize,
		)
		if err != nil {
			return err
		}
		var orphanIDs []string
		for _, item := range batch {
			if item.isOrphan {
				orphanIDs = append(orphanIDs, item.factID)
			}
		}
		if len(orphanIDs) > 0 {
			report.OrphansFound += int64(len(orphanIDs))
			state.Pass3SawOrphans = true
			if state.Pass3Verifying {
				report.OrphansRemaining += int64(len(orphanIDs))
			}
			tx, err := beginner.Begin(ctx)
			if err != nil {
				return fmt.Errorf("begin relationship reference key pass3 orphan delete: %w", err)
			}
			res, delErr := tx.ExecContext(ctx, deleteRelationshipReferenceKeyOrphansSQL, array.StringArray(orphanIDs))
			if delErr != nil {
				_ = tx.Rollback()
				return fmt.Errorf("delete relationship reference key orphans: %w", delErr)
			}
			if err := tx.Commit(); err != nil {
				return fmt.Errorf("commit relationship reference key pass3 orphan delete: %w", err)
			}
			if n, nErr := res.RowsAffected(); nErr == nil {
				report.OrphansDeleted += n
			}
		}
		*batchesUsed++
		if len(batch) > 0 {
			last := batch[len(batch)-1]
			state.Pass3ScopeID = last.scopeID
			state.Pass3GenerationID = last.generationID
			state.Pass3FactID = last.factID
			state.Pass3CursorSet = true
		}
		if len(batch) < pageSize {
			if state.Pass3SawOrphans {
				state.Pass3Verifying = true
				state.Pass3CursorSet = false
				state.Pass3ScopeID = ""
				state.Pass3GenerationID = ""
				state.Pass3FactID = ""
				state.Pass3SawOrphans = false
				continue
			}
			state.Pass3Done = true
			report.OrphansRemaining = 0
			return nil
		}
	}
	return nil
}
