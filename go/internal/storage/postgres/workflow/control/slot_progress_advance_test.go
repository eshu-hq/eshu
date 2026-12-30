// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
)

func slotProgressAdvanceFixture(items []workflow.WorkItem) vulnconfig.OwnedTargetSlotAdvance {
	return vulnconfig.OwnedTargetSlotAdvance{
		CollectorKind:       items[0].CollectorKind,
		CollectorInstanceID: items[0].CollectorInstanceID,
		DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
		WindowStartUnix:     180000,
		PlannedAt:           time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC),
		Slots:               []int{3, 9},
	}
}

// TestWorkflowControlStoreSlotProgressAdvancesOnEveryCommitPath is guard T12
// (#9776). The compare-and-set must run inside the admission transaction, after
// the per-instance advisory lock and before commit, on every path that commits:
// the terminal-run skip, the zero-eligible skip, the insert path, and the
// advance-only path an empty pick takes. Removing it from any one path leaves a
// slot that is oldest at every tick, so the rotation stalls. The planted
// removals recorded in the evidence note turn each subtest RED.
func TestWorkflowControlStoreSlotProgressAdvancesOnEveryCommitPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		rows     []fake.Rows
		advance  bool // advance-only path: no items
		wantCAS  int
		wantLock bool
	}{
		{name: "terminal-run skip", rows: []fake.Rows{{Data: [][]any{{true}}}}},
		{name: "zero-eligible skip", rows: []fake.Rows{{Data: [][]any{{false}}}, {Data: nil}}},
		{name: "insert path", rows: []fake.Rows{
			{Data: [][]any{{false}}},
			{Data: [][]any{{0}, {1}}},
			// The batch insert returns both accepted scopes.
			{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}, {"aws:123456789012:us-east-1:s3"}}},
		}},
		{name: "advance-only path for an empty pick", advance: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder := &orderedStatementRecorder{rows: tc.rows}
			store := NewWorkflowControlStore(recorder)
			run, items := workflowPlanningLockFixture(t)
			advance := slotProgressAdvanceFixture(items)

			var result vulnconfig.SlotAdvanceResult
			var err error
			if tc.advance {
				result, err = store.AdvanceOwnedTargetSlotProgress(context.Background(), advance)
			} else {
				_, result, err = store.CreateRunWithWorkItemsAdvancingSlotProgress(context.Background(), run, items, advance)
			}
			if err != nil {
				t.Fatalf("admission error = %v, want nil", err)
			}

			lockAt := recorder.indexOfStatement("pg_advisory_xact_lock")
			casAt := recorder.indexOfStatement("INSERT INTO owned_target_slot_progress")
			if lockAt < 0 {
				t.Fatal("no planning lock was taken before the slot-progress write (#4586)")
			}
			if casAt < 0 {
				t.Fatal("the slot-progress compare-and-set never ran on this commit path (#9776): the picked slots stay oldest and the rotation stalls")
			}
			if casAt < lockAt {
				t.Fatalf("slot-progress write at statement %d precedes the planning lock at %d: the lock must come first", casAt, lockAt)
			}
			if !tc.advance {
				if readAt := recorder.indexOfStatement("planned_targets"); tc.name != "terminal-run skip" && readAt >= 0 && casAt < readAt {
					t.Fatalf("slot-progress write at %d precedes the planned-target read at %d", casAt, readAt)
				}
			}
			if insertAt := recorder.indexOfStatement("INSERT INTO workflow_work_items"); insertAt >= 0 && casAt < insertAt {
				t.Fatalf("slot-progress write at %d precedes the work-item insert at %d: progress must move with the admission", casAt, insertAt)
			}
			if !recorder.didCommit() || recorder.didRollBack() {
				t.Fatalf("committed=%v rolledBack=%v, want a clean commit so lock, admission and progress move together", recorder.didCommit(), recorder.didRollBack())
			}
			if result.Requested != len(advance.Slots) {
				t.Fatalf("result.Requested = %d, want %d", result.Requested, len(advance.Slots))
			}
			args := recorder.argsOfStatements("INSERT INTO owned_target_slot_progress")
			if len(args) != 5 {
				t.Fatalf("slot-progress write bound %d args, want one statement of 5 (once per transaction)", len(args))
			}
			if got, ok := args[4].([]int64); !ok || !slices.Equal(got, []int64{3, 9}) {
				t.Fatalf("slot-progress write bound slots %v, want [3 9]", args[4])
			}
		})
	}
}

// TestWorkflowControlStoreSlotProgressCompareAndSetIsMonotonic is T8: the
// statement only ever raises last_planned_window_start, so a coordinator whose clock
// is one bucket behind moves zero rows and never regresses a slot, and zero
// moved rows is reported as a lost race rather than an error.
func TestWorkflowControlStoreSlotProgressCompareAndSetIsMonotonic(t *testing.T) {
	t.Parallel()

	if !strings.Contains(workflowSlotProgressAdvanceQuery,
		"WHERE owned_target_slot_progress.last_planned_window_start < EXCLUDED.last_planned_window_start") {
		t.Fatalf("compare-and-set is not monotonic (< on last_planned_window_start):\n%s", workflowSlotProgressAdvanceQuery)
	}
	// Exec 1 is the advisory lock, exec 2 the compare-and-set; it moves 0 rows.
	recorder := &orderedStatementRecorder{execRows: []int64{1, 0}}
	store := NewWorkflowControlStore(recorder)
	_, items := workflowPlanningLockFixture(t)
	result, err := store.AdvanceOwnedTargetSlotProgress(context.Background(), slotProgressAdvanceFixture(items))
	if err != nil {
		t.Fatalf("AdvanceOwnedTargetSlotProgress() error = %v, want nil: a lost race is not an error", err)
	}
	if result.Moved != 0 || !result.LostRace() {
		t.Fatalf("result = %#v, want 0 moved and LostRace", result)
	}
}

func TestWorkflowControlStoreAdvanceWithoutSlotsTakesNoLockAndWritesNothing(t *testing.T) {
	t.Parallel()

	recorder := &orderedStatementRecorder{}
	store := NewWorkflowControlStore(recorder)
	_, items := workflowPlanningLockFixture(t)
	advance := slotProgressAdvanceFixture(items)
	advance.Slots = nil
	result, err := store.AdvanceOwnedTargetSlotProgress(context.Background(), advance)
	if err != nil || result != (vulnconfig.SlotAdvanceResult{}) {
		t.Fatalf("result = %#v, err = %v, want zero result and nil error", result, err)
	}
	if recorder.indexOfStatement("owned_target_slot_progress") >= 0 || recorder.indexOfStatement("pg_advisory_xact_lock") >= 0 {
		t.Fatal("an advance with no slots must not open a transaction or write")
	}
}

// TestWorkflowControlStoreAdvanceOnlyLocksTheItemPathKey pins that the
// advance-only path contends on the same advisory key the admission path takes
// for the same collector instance, so an empty pick and a work-bearing pick of
// two coordinators serialize.
func TestWorkflowControlStoreAdvanceOnlyLocksTheItemPathKey(t *testing.T) {
	t.Parallel()

	_, items := workflowPlanningLockFixture(t)
	advance := slotProgressAdvanceFixture(items)

	viaItems := &orderedStatementRecorder{rows: []fake.Rows{{Data: [][]any{{false}}}, {Data: [][]any{{0}}}}}
	run, _ := workflowPlanningLockFixture(t)
	if _, _, err := NewWorkflowControlStore(viaItems).CreateRunWithWorkItemsAdvancingSlotProgress(context.Background(), run, items[:1], advance); err != nil {
		t.Fatalf("admission error = %v", err)
	}
	advanceOnly := &orderedStatementRecorder{}
	if _, err := NewWorkflowControlStore(advanceOnly).AdvanceOwnedTargetSlotProgress(context.Background(), advance); err != nil {
		t.Fatalf("advance-only error = %v", err)
	}
	a := viaItems.argsOfStatements("pg_advisory_xact_lock")
	b := advanceOnly.argsOfStatements("pg_advisory_xact_lock")
	if len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Fatalf("lock keys differ: item path %v, advance-only path %v", a, b)
	}
}

// TestWorkflowControlStoreSlotProgressRejectsUnsafeAdvances covers the P3-2 and
// P3-3 review findings. A duplicate slot makes the upsert fail with "cannot
// affect row a second time", and an advance whose collector kind or instance
// differs from the admitted items would write progress under a lock the
// transaction does not hold. Both are refused before any statement runs.
func TestWorkflowControlStoreSlotProgressRejectsUnsafeAdvances(t *testing.T) {
	t.Parallel()

	run, items := workflowPlanningLockFixture(t)
	cases := []struct {
		name    string
		mutate  func(*vulnconfig.OwnedTargetSlotAdvance)
		wantErr string
	}{
		{"negative slot", func(a *vulnconfig.OwnedTargetSlotAdvance) { a.Slots = []int{-1} }, "outside"},
		{"slot at upper bound", func(a *vulnconfig.OwnedTargetSlotAdvance) { a.Slots = []int{vulnconfig.OwnedPackageVirtualSlotCount} }, "outside"},
		{"duplicate slot", func(a *vulnconfig.OwnedTargetSlotAdvance) { a.Slots = []int{3, 3} }, "duplicate"},
		{"other collector instance", func(a *vulnconfig.OwnedTargetSlotAdvance) { a.CollectorInstanceID = "other-instance" }, "does not match"},
		{"other collector kind", func(a *vulnconfig.OwnedTargetSlotAdvance) { a.CollectorKind = "some_other_kind" }, "does not match"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder := &orderedStatementRecorder{}
			store := NewWorkflowControlStore(recorder)
			advance := slotProgressAdvanceFixture(items)
			tc.mutate(&advance)

			_, _, err := store.CreateRunWithWorkItemsAdvancingSlotProgress(context.Background(), run, items, advance)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
			}
			if len(recorder.statements) != 0 {
				t.Fatalf("ran %d statements before refusing an unsafe advance, want none", len(recorder.statements))
			}
		})
	}
}

type failingRowsAffectedResult struct{ err error }

func (r failingRowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r failingRowsAffectedResult) RowsAffected() (int64, error) { return 0, r.err }

type scriptedTx struct {
	beginErr  error
	commitErr error
	execFn    func(call int, query string, args ...any) (sql.Result, error)
	queryFn   func(call int, query string, args ...any) (db.Rows, error)
	execCalls int
	qCalls    int
}

func (s *scriptedTx) Begin(context.Context) (db.Transaction, error) {
	if s.beginErr != nil {
		return nil, s.beginErr
	}
	return s, nil
}

func (s *scriptedTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.execCalls++
	if s.execFn != nil {
		return s.execFn(s.execCalls, query, args...)
	}
	return fakeResultWithRowsAffected{rowsAffected: 1}, nil
}

func (s *scriptedTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	s.qCalls++
	if s.queryFn != nil {
		return s.queryFn(s.qCalls, query, args...)
	}
	return &fake.Rows{}, nil
}

func (s *scriptedTx) Commit() error   { return s.commitErr }
func (s *scriptedTx) Rollback() error { return nil }

type scriptedScanRows struct {
	hasRow   bool
	read     bool
	scanFn   func(dest ...any) error
	closeErr error
}

func (r *scriptedScanRows) Next() bool {
	if !r.hasRow || r.read {
		return false
	}
	r.read = true
	return true
}

func (r *scriptedScanRows) Scan(dest ...any) error {
	if r.scanFn != nil {
		return r.scanFn(dest...)
	}
	return nil
}

func (r *scriptedScanRows) Err() error   { return nil }
func (r *scriptedScanRows) Close() error { return r.closeErr }

func TestWorkflowControlStoreSlotProgressWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom-slot-progress")
	_, items := workflowPlanningLockFixture(t)
	advance := slotProgressAdvanceFixture(items)

	cases := []struct {
		name string
		tx   *scriptedTx
	}{
		{name: "begin", tx: &scriptedTx{beginErr: sentinel}},
		{name: "lock", tx: &scriptedTx{execFn: func(call int, _ string, _ ...any) (sql.Result, error) {
			if call == 1 {
				return nil, sentinel
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		}}},
		{name: "write progress", tx: &scriptedTx{execFn: func(call int, _ string, _ ...any) (sql.Result, error) {
			if call == 2 {
				return nil, sentinel
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		}}},
		{name: "rows affected", tx: &scriptedTx{execFn: func(call int, _ string, _ ...any) (sql.Result, error) {
			if call == 2 {
				return failingRowsAffectedResult{err: sentinel}, nil
			}
			return fakeResultWithRowsAffected{rowsAffected: 1}, nil
		}}},
		{name: "commit", tx: &scriptedTx{commitErr: sentinel}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := NewWorkflowControlStore(tc.tx)
			_, err := store.AdvanceOwnedTargetSlotProgress(context.Background(), advance)
			if !errors.Is(err, sentinel) {
				t.Fatalf("error = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

func TestWorkflowControlStoreGuardedRunWrapsErrors(t *testing.T) {
	t.Parallel()

	run, items := workflowPlanningLockFixture(t)
	advance := slotProgressAdvanceFixture(items)

	t.Run("run validate wrapped", func(t *testing.T) {
		t.Parallel()
		badRun := run
		badRun.RunID = ""
		_, _, err := NewWorkflowControlStore(&scriptedTx{}).CreateRunWithWorkItemsAdvancingSlotProgress(
			context.Background(), badRun, items, advance)
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("error = %v, want wrapped validation error", err)
		}
	})

	t.Run("item validate wrapped", func(t *testing.T) {
		t.Parallel()
		badItems := append([]workflow.WorkItem(nil), items...)
		badItems[0].WorkItemID = ""
		_, _, err := NewWorkflowControlStore(&scriptedTx{}).CreateRunWithWorkItemsAdvancingSlotProgress(
			context.Background(), run, badItems, advance)
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("error = %v, want wrapped item validation error", err)
		}
	})

	sentinel := errors.New("boom-guarded-run")
	commitCases := []struct {
		name string
		tx   *scriptedTx
	}{
		{name: "begin", tx: &scriptedTx{beginErr: sentinel}},
		{name: "commit terminal skip", tx: &scriptedTx{
			commitErr: sentinel,
			queryFn: func(_ int, _ string, _ ...any) (db.Rows, error) {
				return &fake.Rows{Data: [][]any{{true}}}, nil
			},
		}},
		{name: "commit zero-eligible skip", tx: &scriptedTx{
			commitErr: sentinel,
			queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return &fake.Rows{Data: [][]any{{false}}}, nil
				}
				return &fake.Rows{}, nil
			},
		}},
		{name: "commit insert path", tx: &scriptedTx{
			commitErr: sentinel,
			queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
				switch call {
				case 1:
					return &fake.Rows{Data: [][]any{{false}}}, nil
				case 2:
					return &fake.Rows{Data: [][]any{{0}}}, nil
				default:
					return &fake.Rows{Data: [][]any{{"aws:123456789012:us-east-1:lambda"}}}, nil
				}
			},
		}},
	}
	for _, tc := range commitCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := NewWorkflowControlStore(tc.tx).CreateRunWithWorkItemsAdvancingSlotProgress(
				context.Background(), run, items, advance)
			if !errors.Is(err, sentinel) {
				t.Fatalf("error = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

func TestWorkflowControlStoreGetScannerImageTargetWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom-scanner-lookup")
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	baseTarget := vulnconfig.ScannerImageTarget{
		WorkItemID:             "wi-1",
		AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
		AuthorizationDomain:    "registry.example.test",
		ManifestDigest:         digest,
	}
	scanScopeID := vulnconfig.ScannerImageTargetScopeID(baseTarget)
	authRow := func() db.Rows {
		return &fake.Rows{Data: [][]any{{
			scanScopeID, "gen-1", "binding-1", "wi-1", "claim-1", int64(3), "owner-1", []byte(`{"ok":true}`),
		}}}
	}
	validLookupRow := func(closeErr error) db.Rows {
		return &scriptedScanRows{
			hasRow:   true,
			closeErr: closeErr,
			scanFn: func(dest ...any) error {
				*dest[0].(*string) = scanScopeID
				*dest[1].(*vulnconfig.ScannerAuthorizationNamespace) = vulnconfig.ScannerAuthorizationLocal
				*dest[2].(*string) = ""
				*dest[3].(*string) = ""
				*dest[4].(*string) = ""
				*dest[5].(*string) = "registry.example.test"
				*dest[6].(*string) = digest
				*dest[7].(*int64) = 7
				*dest[8].(*string) = "k8s-1"
				*dest[9].(*string) = "kubernetes://prod"
				*dest[10].(*string) = "src-gen-1"
				*dest[11].(*string) = "registry.example.test"
				*dest[12].(*string) = "team/app"
				*dest[13].(*string) = digest
				*dest[14].(*vulnconfig.ScannerRuntimeDigestKind) = vulnconfig.ScannerRuntimeDigestManifest
				*dest[15].(*string) = "registry.example.test/team/app:v1"
				*dest[16].(*sql.NullString) = sql.NullString{}
				*dest[17].(*string) = ""
				*dest[18].(*string) = "scanner-1"
				*dest[19].(*[]byte) = []byte(`{}`)
				*dest[20].(*string) = "binding-1"
				*dest[21].(*string) = "gen-1"
				return nil
			},
		}
	}

	cases := []struct {
		name string
		tx   *scriptedTx
	}{
		{name: "begin", tx: &scriptedTx{beginErr: sentinel}},
		{name: "query", tx: &scriptedTx{queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
			if call == 1 {
				return authRow(), nil
			}
			return nil, sentinel
		}}},
		{name: "scan", tx: &scriptedTx{queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
			if call == 1 {
				return authRow(), nil
			}
			return &scriptedScanRows{hasRow: true, scanFn: func(...any) error { return sentinel }}, nil
		}}},
		{name: "close", tx: &scriptedTx{queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
			if call == 1 {
				return authRow(), nil
			}
			return validLookupRow(sentinel), nil
		}}},
		{name: "commit", tx: &scriptedTx{
			commitErr: sentinel,
			queryFn: func(call int, _ string, _ ...any) (db.Rows, error) {
				if call == 1 {
					return authRow(), nil
				}
				return validLookupRow(nil), nil
			},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := NewWorkflowControlStore(tc.tx)
			_, err := store.GetScannerImageTarget(context.Background(), "wi-1", "claim-1", 3, "owner-1")
			if !errors.Is(err, sentinel) {
				t.Fatalf("error = %v, want wrapped %v", err, sentinel)
			}
		})
	}
}

func TestAdmitScannerBindingsPassesVerificationOnlyForConfigDigest(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		digestKind vulnconfig.ScannerRuntimeDigestKind
		wantID     any
		wantEpoch  any
	}{
		{
			name:       "config digest binds manifest verification",
			digestKind: vulnconfig.ScannerRuntimeDigestConfig,
			wantID:     "verify-123",
			wantEpoch:  int64(9),
		},
		{
			name:       "manifest digest leaves verification nil",
			digestKind: vulnconfig.ScannerRuntimeDigestManifest,
			wantID:     nil,
			wantEpoch:  nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tx := &fake.ExecQueryer{}
			plan := &scannerAdmissionPlan{
				item: workflow.WorkItem{CollectorInstanceID: "scanner-1"},
				target: vulnconfig.ScannerImageTarget{
					ScanTargetID:           "scan-target-1",
					AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
					AuthorizationDomain:    "registry.example.test",
					ManifestDigest:         "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					Sources: []vulnconfig.ScannerImageSourceBinding{
						{
							SourceObservationID:       7,
							SourceCollectorInstanceID: "k8s-1",
							SourceScopeID:             "kubernetes://prod",
							SourceGenerationID:        "gen-1",
							Registry:                  "registry.example.test",
							Repository:                "team/app",
							RuntimeDigest:             "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
							RuntimeDigestKind:         tc.digestKind,
							RuntimeImageReference:     "registry.example.test/team/app:v1",
							ManifestVerificationID:    "verify-123",
						},
					},
				},
				proofs: map[int64]scannerSourceProof{
					7: {
						sourcePayloadHash:         "payload-hash",
						domainConfigHash:          "domain-hash",
						manifestVerificationEpoch: 9,
					},
				},
			}
			if err := admitScannerBindings(context.Background(), tx, plan); err != nil {
				t.Fatalf("admitScannerBindings() error = %v, want nil", err)
			}
			if len(tx.Execs) != 2 {
				t.Fatalf("len(tx.Execs) = %d, want 2", len(tx.Execs))
			}
			args := tx.Execs[1].Args
			if args[len(args)-2] != tc.wantID || args[len(args)-1] != tc.wantEpoch {
				t.Fatalf("verification args = (%#v, %#v), want (%#v, %#v)",
					args[len(args)-2], args[len(args)-1], tc.wantID, tc.wantEpoch)
			}
		})
	}
}

func TestProveScannerSourceChecksConfigManifestVerification(t *testing.T) {
	t.Parallel()

	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		name           string
		digestKind     vulnconfig.ScannerRuntimeDigestKind
		verificationID string
		verifyEpoch    int64
		wantErr        error
	}{
		{
			name:        "manifest digest succeeds without verification epoch",
			digestKind:  vulnconfig.ScannerRuntimeDigestManifest,
			verifyEpoch: 0,
		},
		{
			name:           "config digest rejects zero verification epoch",
			digestKind:     vulnconfig.ScannerRuntimeDigestConfig,
			verificationID: "verify-1",
			verifyEpoch:    0,
			wantErr:        ErrScannerTargetNotAuthorized,
		},
		{
			name:           "config digest succeeds with verification id and positive epoch",
			digestKind:     vulnconfig.ScannerRuntimeDigestConfig,
			verificationID: "verify-1",
			verifyEpoch:    5,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			source := vulnconfig.ScannerImageSourceBinding{
				SourceObservationID:       7,
				SourceCollectorInstanceID: "k8s-1",
				SourceScopeID:             "kubernetes://prod",
				SourceGenerationID:        "gen-1",
				Registry:                  "registry.example.test",
				Repository:                "team/app",
				RuntimeDigest:             digest,
				RuntimeDigestKind:         tc.digestKind,
				RuntimeImageReference:     "registry.example.test/team/app:v1",
				ManifestVerificationID:    tc.verificationID,
			}
			tx := &scriptedTx{
				queryFn: func(_ int, _ string, _ ...any) (db.Rows, error) {
					return &fake.Rows{Data: [][]any{{
						"k8s-1", "kubernetes://prod", "gen-1", "registry.example.test", "team/app",
						"registry.example.test/team/app:v1", digest, string(tc.digestKind),
						"payload-hash", "domain-hash", []byte(`{}`),
						int64(1), int64(2), int64(3), int64(4), int64(5), int64(6), int64(7), int64(8),
						int64(9), "db-1", tc.verifyEpoch,
					}}}, nil
				},
			}
			_, err := proveScannerSource(context.Background(), tx,
				workflow.WorkItem{CollectorInstanceID: "scanner-1"},
				vulnconfig.ScannerImageTarget{
					AuthorizationNamespace: vulnconfig.ScannerAuthorizationLocal,
					AuthorizationDomain:    "registry.example.test",
					ManifestDigest:         digest,
				},
				source,
				vulnconfig.RunningImageDiscoveryRequest{
					ScannerCollectorInstanceID: "scanner-1",
					AuthorizationNamespace:     vulnconfig.ScannerAuthorizationLocal,
					ExpectedRolePolicyRevision: 9,
					ExpectedDatabaseIdentity:   "db-1",
				},
			)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("proveScannerSource() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}
