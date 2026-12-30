// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Test-only seam for the external (package generation_test) live proofs.
// Nothing here ships: it names internals the live proofs pin so the
// production surface stays receiver-complete.

// RetentionCandidateForTest names the prune candidate for external tests.
// The struct and its fields stay private.
type RetentionCandidateForTest = Candidate

// NewRetentionCandidateForTest builds the candidate the predrain-batch
// proofs target. It replaces the struct literals: the only way to set
// these fields without exporting them.
func NewRetentionCandidateForTest(scopeID, generationID, scopeKind string, supersededAt, observedAt time.Time, retentionClass string) RetentionCandidateForTest {
	return Candidate{
		ScopeID:        scopeID,
		GenerationID:   generationID,
		ScopeKind:      scopeKind,
		SupersededAt:   supersededAt,
		ObservedAt:     observedAt,
		RetentionClass: retentionClass,
	}
}

// RetentionCandidateFieldsForTest reads the generation ID and the
// never-prunable legs an external proof asserts on.
func RetentionCandidateFieldsForTest(c RetentionCandidateForTest) (generationID string, uncovered, deltaProtected bool) {
	return c.GenerationID, c.Uncovered, c.DeltaProtected
}

// ScanRetentionCandidatesForTest is the candidate-scan the relock and
// replay proofs drive directly. Var alias, no wrapper body.
var ScanRetentionCandidatesForTest = ScanCandidates

// ChunkPredrainBatchResultForTest carries exactly the predrain-batch
// outcomes the live proofs assert: committed/drained, the stop reason,
// facts deleted, and elapsed.
type ChunkPredrainBatchResultForTest struct {
	Committed    bool
	Drained      bool
	Stopped      string
	FactsDeleted int64
	Elapsed      time.Duration
}

// PredrainChunkBatchForTest runs one predrain batch over a single target
// candidate and unpacks the asserted outcomes. ChunkPredrainBatchResult
// and ChunkCounts stay private.
func PredrainChunkBatchForTest(ctx context.Context, s GenerationRetentionStore, beginner db.Beginner, now time.Time, policy GenerationRetentionPolicy, target RetentionCandidateForTest, chunkRows int) (ChunkPredrainBatchResultForTest, error) {
	result, err := s.PredrainChunkBatch(ctx, beginner, now, policy, target, chunkRows)
	return ChunkPredrainBatchResultForTest{
		Committed:    result.Committed,
		Drained:      result.Drained,
		Stopped:      string(result.Stopped),
		FactsDeleted: result.Chunk.FactsDeleted,
		Elapsed:      result.Elapsed,
	}, err
}

// Stop reasons the external proofs compare verbatim.
const (
	ChunkPredrainStopIneligibleForTest = string(ChunkPredrainStopIneligible)
	ChunkPredrainStopRowBusyForTest    = string(ChunkPredrainStopRowBusy)
)

// LockAndRecheckCandidateWorkForTest runs the work-lock recheck and
// returns only the kept count, matching the external proof's sole
// assertion. newGenerationRetentionResult stays private.
func LockAndRecheckCandidateWorkForTest(ctx context.Context, s GenerationRetentionStore, tx db.Transaction, candidates []RetentionCandidateForTest) (kept int, err error) {
	result := newGenerationRetentionResult()
	keptCandidates, err := s.LockAndRecheckCandidateWork(ctx, tx, candidates, &result)
	return len(keptCandidates), err
}

// The plan-guard and visibility helpers below serve the external
// row-count/visibility live proofs, which cannot import this package's
// internal test files.

// RetentionGuardedPlanViolationsForTest is the plan-violation checker the
// cold-plan guards run. Var alias, no wrapper body.
var RetentionGuardedPlanViolationsForTest = retentionGuardedPlanViolations

// RetentionWorkItemsPlanViolations10525ForTest is the work-arm plan
// checker. Var alias, no wrapper body.
var RetentionWorkItemsPlanViolations10525ForTest = retentionWorkItemsPlanViolations10525

// GuardedTableVisibility10512ForTest names the pg_class visibility row.
type GuardedTableVisibility10512ForTest = guardedTableVisibility10512

// RetentionGuardedVisibilityTables10512ForTest lists the tables the
// visibility poll re-vacuums and asserts on. Var alias, no wrapper body.
var RetentionGuardedVisibilityTables10512ForTest = retentionGuardedVisibilityTables10512

// RetentionGuardedPlanFailure10512ForTest formats a guard failure.
// Var alias, no wrapper body.
var RetentionGuardedPlanFailure10512ForTest = retentionGuardedPlanFailure10512

// QueryGuardedTableVisibility10512ForTest reads pg_class visibility.
// Var alias, no wrapper body.
var QueryGuardedTableVisibility10512ForTest = queryGuardedTableVisibility10512

// RequireGuardedTablesVisible10512ForTest fails unless the visibility map
// reads settled. Var alias, no wrapper body.
var RequireGuardedTablesVisible10512ForTest = requireGuardedTablesVisible10512

// RetentionTestScopesForTest returns n copies of scopeID for the countRows
// probes. Var alias, no wrapper body.
var RetentionTestScopesForTest = retentionTestScopes
