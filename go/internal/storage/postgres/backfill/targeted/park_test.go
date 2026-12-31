// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func targetedSpanRecorder() (*tracetest.SpanRecorder, *sdktrace.TracerProvider) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	return recorder, provider
}

func findTargetedPassSpan(t *testing.T, ended []sdktrace.ReadOnlySpan) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range ended {
		if span.Name() == "relationship.backfill_deferred_targeted" {
			return span
		}
	}
	t.Fatalf("no relationship.backfill_deferred_targeted span in %d ended spans", len(ended))
	return nil
}

func spanAttrValue(t *testing.T, span sdktrace.ReadOnlySpan, key string) attribute.Value {
	t.Helper()
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value
		}
	}
	t.Fatalf("span %q missing attribute %q", span.Name(), key)
	return attribute.Value{}
}

// TestTargetedPassOwedPartitionParkWithholdsPublicationReopenAndOwedClear
// covers an owed partition breaching its fact-load budget (#11536):
//   - returns ErrTargetedMaintenanceFactLoadBudgetExceeded and populates result.Parked;
//   - queries the parked owed partition at most once across closure rounds and pass load;
//   - publishes/memoizes/reopens/clears healthy owed and promoted siblings;
//   - withholds phase, memo, FlagInFlightReplay, work-item reopen, and ClearReopenOwed
//     for the parked partition;
//   - records parked_partitions=1 in completion logs and parked_partition_count=1 on the span.
func TestTargetedPassOwedPartitionParkWithholdsPublicationReopenAndOwedClear(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	recorder, provider := targetedSpanRecorder()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	database := newProbeDB()
	// Leave partition 2 without a committed phase so closure promotes it in round 0 -> round 1,
	// exercising both multi-round closure discovery and the main pass load.
	database.seedOwed(probePartition(0))
	database.seedOwed(probePartition(1))
	database.factLoadErrByScope[probeScope(0)] = fmt.Errorf(
		"partition %s/%s: %w", probeScope(0), probeGen(0), backfill.ErrRelationshipFactLoadBudgetExceeded,
	)

	store := newProbeStore(database, 1)
	database.setPass(1)
	result, err := store.RunDeferredRelationshipMaintenanceForPartitions(
		context.Background(), provider.Tracer("test"), nil, probeOwed(0, 1),
	)
	if !errors.Is(err, targeted.ErrTargetedMaintenanceFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, want errors.Is(_, ErrTargetedMaintenanceFactLoadBudgetExceeded)\nlogs:\n%s", err, logs.String())
	}
	if len(database.unknown) != 0 {
		t.Fatalf("unknown queries: %v", database.unknown)
	}

	wantParked := []pgingestion.OwedPartition{{ScopeID: probeScope(0), GenerationID: probeGen(0)}}
	if !reflect.DeepEqual(result.Parked, wantParked) {
		t.Fatalf("result.Parked = %v, want %v", result.Parked, wantParked)
	}
	if got := database.factLoadCount(probeScope(0)); got != 1 {
		t.Fatalf("parked owed scope %q fact-load query count = %d, want 1 (closure.parked must not be re-queried)", probeScope(0), got)
	}

	// Healthy owed (partition 1) and promoted inbound sibling (partition 2) publish, reopen, and clear owed rows.
	reopened := reopenedIn(database, 1)
	for _, healthyIdx := range []int{1, 2} {
		part := probePartition(healthyIdx)
		if !database.hasPhaseWrite(1, part) {
			t.Fatalf("healthy sibling %v did not publish a phase row", part)
		}
		if _, ok := database.memo[part]; !ok {
			t.Fatalf("healthy sibling %v did not write a memo row", part)
		}
		for _, itemID := range []string{fmt.Sprintf("wi-dm-%02d", healthyIdx), fmt.Sprintf("wi-ci-%02d", healthyIdx)} {
			if !reopened[itemID] {
				t.Fatalf("healthy sibling work item %s not reopened (reopened=%v)", itemID, database.reopened[1])
			}
		}
		if database.isOwed(part) {
			t.Fatalf("healthy sibling %v still has owed rows after reopen", part)
		}
	}

	// Parked partition 0 withholds phase, memo, FlagInFlightReplay, item reopens, and ClearReopenOwed.
	parkedPart := probePartition(0)
	if database.hasPhaseWrite(1, parkedPart) {
		t.Fatalf("parked partition %v published a phase row", parkedPart)
	}
	if _, ok := database.memo[parkedPart]; ok {
		t.Fatalf("parked partition %v wrote a memo row", parkedPart)
	}
	if database.hasReplayFlag(1, parkedPart) {
		t.Fatalf("parked partition %v triggered FlagInFlightReplay", parkedPart)
	}
	if reopened["wi-dm-00"] || reopened["wi-ci-00"] {
		t.Fatalf("parked partition %v reopened work items: %v", parkedPart, database.reopened[1])
	}
	if database.hasOwedDelete(1, parkedPart) || !database.isOwed(parkedPart) {
		t.Fatalf("parked partition %v cleared or lost pre-existing owed rows (hasOwedDelete=%t, isOwed=%t)",
			parkedPart, database.hasOwedDelete(1, parkedPart), database.isOwed(parkedPart))
	}

	wantOutcomes := []pgingestion.TargetedMaintenanceOutcome{
		{Partition: pgingestion.OwedPartition{ScopeID: probeScope(0), GenerationID: probeGen(0)}, Kind: pgingestion.TargetedMaintenanceRetry},
		{Partition: pgingestion.OwedPartition{ScopeID: probeScope(1), GenerationID: probeGen(1)}, Kind: pgingestion.TargetedMaintenancePublished},
	}
	if !reflect.DeepEqual(result.Outcomes, wantOutcomes) {
		t.Fatalf("result.Outcomes = %v, want %v", result.Outcomes, wantOutcomes)
	}

	span := findTargetedPassSpan(t, recorder.Ended())
	if span.Status().Code == codes.Error {
		t.Fatalf("span status = %v, want non-error for designed refusal", span.Status())
	}
	if got := spanAttrValue(t, span, "outcome").AsString(); got != "fact_load_budget_exceeded" {
		t.Fatalf("span outcome = %q, want fact_load_budget_exceeded", got)
	}
	if got := spanAttrValue(t, span, "parked_partition_count").AsInt64(); got != 1 {
		t.Fatalf("span parked_partition_count = %d, want 1", got)
	}
	logText := logs.String()
	if !strings.Contains(logText, "deferred_backfill_targeted_completed outcome=fact_load_budget_exceeded ") ||
		!strings.Contains(logText, "parked_partitions=1") {
		t.Fatalf("targeted completion log missing outcome=fact_load_budget_exceeded or parked_partitions=1\nlogs:\n%s", logText)
	}
}

// TestTargetedPassNonOwedSiblingParkSucceedsAndWithholdsParkedSibling covers a
// non-owed inbound closure sibling breaching its fact-load budget (#11536):
// the pass returns nil, publishes/reopens/clears the owed partition, and
// withholds phase, memo, FlagInFlightReplay, reopens, and ClearReopenOwed for
// the parked non-owed sibling.
func TestTargetedPassNonOwedSiblingParkSucceedsAndWithholdsParkedSibling(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	recorder, provider := targetedSpanRecorder()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	database := newProbeDB()
	// Pre-commit partition 2's phase so it stays a non-owed inbound sibling in closure.load.
	database.phase[probePartition(2)] = struct{}{}
	database.seedOwed(probePartition(2))
	database.factLoadErrByScope[probeScope(2)] = &pgconn.PgError{
		Code:    "57014",
		Message: "canceling statement due to statement timeout",
	}

	store := newProbeStore(database, 1)
	database.setPass(1)
	result, err := store.RunDeferredRelationshipMaintenanceForPartitions(
		context.Background(), provider.Tracer("test"), nil, probeOwed(0),
	)
	if err != nil {
		t.Fatalf("err = %v, want nil when only a non-owed sibling parks\nlogs:\n%s", err, logs.String())
	}

	wantParked := []pgingestion.OwedPartition{{ScopeID: probeScope(2), GenerationID: probeGen(2)}}
	if !reflect.DeepEqual(result.Parked, wantParked) {
		t.Fatalf("result.Parked = %v, want %v", result.Parked, wantParked)
	}

	owedPart := probePartition(0)
	if !database.hasPhaseWrite(1, owedPart) {
		t.Fatalf("owed partition %v did not publish a phase row", owedPart)
	}
	if _, ok := database.memo[owedPart]; !ok {
		t.Fatalf("owed partition %v did not write a memo row", owedPart)
	}
	reopened := reopenedIn(database, 1)
	if !reopened["wi-dm-00"] || !reopened["wi-ci-00"] {
		t.Fatalf("owed partition %v work items not reopened: %v", owedPart, database.reopened[1])
	}
	if database.isOwed(owedPart) {
		t.Fatalf("owed partition %v still has owed rows after reopen", owedPart)
	}

	parkedSibling := probePartition(2)
	if database.hasPhaseWrite(1, parkedSibling) {
		t.Fatalf("parked sibling %v wrote a phase row in pass 1", parkedSibling)
	}
	if _, ok := database.memo[parkedSibling]; ok {
		t.Fatalf("parked sibling %v wrote a memo row", parkedSibling)
	}
	if database.hasReplayFlag(1, parkedSibling) {
		t.Fatalf("parked sibling %v triggered FlagInFlightReplay", parkedSibling)
	}
	if reopened["wi-dm-02"] || reopened["wi-ci-02"] {
		t.Fatalf("parked sibling %v reopened work items: %v", parkedSibling, database.reopened[1])
	}
	if database.hasOwedDelete(1, parkedSibling) || !database.isOwed(parkedSibling) {
		t.Fatalf("parked sibling %v cleared or lost pre-existing owed rows (hasOwedDelete=%t, isOwed=%t)",
			parkedSibling, database.hasOwedDelete(1, parkedSibling), database.isOwed(parkedSibling))
	}

	span := findTargetedPassSpan(t, recorder.Ended())
	if got := spanAttrValue(t, span, "outcome").AsString(); got != "completed" {
		t.Fatalf("span outcome = %q, want completed", got)
	}
	if got := spanAttrValue(t, span, "parked_partition_count").AsInt64(); got != 1 {
		t.Fatalf("span parked_partition_count = %d, want 1", got)
	}
	logText := logs.String()
	if !strings.Contains(logText, "deferred_backfill_targeted_completed outcome=completed ") ||
		!strings.Contains(logText, "parked_partitions=1") {
		t.Fatalf("targeted completion log missing outcome=completed or parked_partitions=1\nlogs:\n%s", logText)
	}
}

// TestTargetedPassNonBudgetErrorFailsLoudWithoutParking pins that non-budget
// partition load failures (on either an owed partition or a non-owed sibling)
// still abort the pass loudly without parking or publishing any partition.
func TestTargetedPassNonBudgetErrorFailsLoudWithoutParking(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failScope string
	}{
		{name: "owed_partition", failScope: probeScope(0)},
		{name: "non_owed_sibling", failScope: probeScope(2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := logging.CaptureStandardLogger(t)
			recorder, provider := targetedSpanRecorder()
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

			database := newProbeDB()
			database.phase[probePartition(2)] = struct{}{}
			plainErr := errors.New("connection reset by peer")
			database.factLoadErrByScope[tc.failScope] = plainErr

			store := newProbeStore(database, 1)
			database.setPass(1)
			result, err := store.RunDeferredRelationshipMaintenanceForPartitions(
				context.Background(), provider.Tracer("test"), nil, probeOwed(0),
			)
			if err == nil {
				t.Fatal("err = nil, want loud pass failure")
			}
			if !errors.Is(err, plainErr) {
				t.Fatalf("err = %v, want errors.Is(_, %v)", err, plainErr)
			}
			if errors.Is(err, targeted.ErrTargetedMaintenanceFactLoadBudgetExceeded) {
				t.Fatalf("err = %v, must not classify as ErrTargetedMaintenanceFactLoadBudgetExceeded", err)
			}
			if got := targeted.TargetedMaintenanceReason(err); got != "error" {
				t.Fatalf("TargetedMaintenanceReason(err) = %q, want \"error\"", got)
			}
			if len(result.Parked) != 0 {
				t.Fatalf("result.Parked = %v, want empty", result.Parked)
			}
			if len(database.phaseWrites[1]) != 0 || len(database.memo) != 0 || len(database.reopened[1]) != 0 {
				t.Fatalf("failed pass wrote phaseWrites=%d memo=%d reopened=%d, want 0/0/0",
					len(database.phaseWrites[1]), len(database.memo), len(database.reopened[1]))
			}
			span := findTargetedPassSpan(t, recorder.Ended())
			if span.Status().Code != codes.Error {
				t.Fatalf("span status = %v, want codes.Error", span.Status())
			}
			if got := spanAttrValue(t, span, "parked_partition_count").AsInt64(); got != 0 {
				t.Fatalf("span parked_partition_count = %d, want 0", got)
			}
			if strings.Contains(logs.String(), "deferred_backfill_partition_parked ") {
				t.Fatalf("non-budget failure logged a partition park\nlogs:\n%s", logs.String())
			}
		})
	}
}

// TestTargetedPassSkipSetUnavailableMatchesMemoLookupStatus pins that
// result.SkipSetUnavailable is false when the memo lookup succeeds and true
// when the memo lookup errors.
func TestTargetedPassSkipSetUnavailableMatchesMemoLookupStatus(t *testing.T) {
	t.Run("memo_lookup_succeeds", func(t *testing.T) {
		database := newProbeDB()
		store := newProbeStore(database, 1)
		database.setPass(1)
		result, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(0),
		)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if result.SkipSetUnavailable {
			t.Fatal("result.SkipSetUnavailable = true, want false when memo lookup succeeds")
		}
	})

	t.Run("memo_lookup_errors", func(t *testing.T) {
		database := newProbeDB()
		database.memoLookupErr = errors.New("memo read unavailable")
		store := newProbeStore(database, 1)
		database.setPass(1)
		result, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(0),
		)
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if !result.SkipSetUnavailable {
			t.Fatal("result.SkipSetUnavailable = false, want true when memo lookup errors")
		}
	})
}

// TestTargetedPassModuleSourceRetractionGatesOnHasAnchorsAndExcludesParked pins
// the #13678 targeted-pass retraction invariants:
//   - when the catalog has no anchors (hasAnchors == false), fact loading is
//     skipped so zero TERRAFORM_MODULE_SOURCE retractions may run;
//   - when anchors exist, loaded partitions retract stale module-source rows
//     while budget-parked and memo-skipped partitions do not.
func TestTargetedPassModuleSourceRetractionGatesOnHasAnchorsAndExcludesParked(t *testing.T) {
	t.Run("no_anchors_skips_retraction", func(t *testing.T) {
		database := newProbeDB()
		database.emptyCatalog = true
		store := newProbeStore(database, 1)
		database.setPass(1)
		if _, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(0),
		); err != nil {
			t.Fatalf("RunDeferredRelationshipMaintenanceForPartitions() error = %v", err)
		}
		if got := database.moduleSourceRetracts[1]; len(got) != 0 {
			t.Fatalf("no-anchor pass moduleSourceRetracts = %v, want none", got)
		}
	})

	t.Run("anchors_retract_loaded_and_exclude_parked_and_memo_hit", func(t *testing.T) {
		database := newProbeDB()
		database.seedOwed(probePartition(0))
		database.seedOwed(probePartition(1))
		database.factLoadErrByScope[probeScope(0)] = fmt.Errorf(
			"partition %s/%s: %w", probeScope(0), probeGen(0), backfill.ErrRelationshipFactLoadBudgetExceeded,
		)
		store := newProbeStore(database, 1)
		database.setPass(1)
		_, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(0, 1),
		)
		if !errors.Is(err, targeted.ErrTargetedMaintenanceFactLoadBudgetExceeded) {
			t.Fatalf("err = %v, want ErrTargetedMaintenanceFactLoadBudgetExceeded", err)
		}
		retracts := make(map[string]bool, len(database.moduleSourceRetracts[1]))
		for _, pair := range database.moduleSourceRetracts[1] {
			retracts[pair] = true
		}
		if retracts["gen-00|repo-00"] {
			t.Fatalf("parked partition gen-00|repo-00 must not retract module-source evidence: %v", database.moduleSourceRetracts[1])
		}
		for _, want := range []string{"gen-01|repo-01", "gen-02|repo-02"} {
			if !retracts[want] {
				t.Fatalf("loaded partition %s missing from moduleSourceRetracts = %v", want, database.moduleSourceRetracts[1])
			}
		}

		// Pass 2: request both owed partitions 0 and 1 so scope-01/gen-01 is in
		// closure.load (verified via result.Loaded), already memo-hit from pass
		// 1 (verified via zero extra fact-load queries), and therefore excluded
		// from TERRAFORM_MODULE_SOURCE retraction while freshly loaded
		// scope-00/gen-00 retracts.
		delete(database.factLoadErrByScope, probeScope(0))
		priorScope1Loads := database.factLoadCount(probeScope(1))
		database.setPass(2)
		pass2Res, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(0, 1),
		)
		if err != nil {
			t.Fatalf("pass 2 error = %v", err)
		}
		loadedScope1 := false
		for _, p := range pass2Res.Loaded {
			if p.ScopeID == probeScope(1) && p.GenerationID == probeGen(1) {
				loadedScope1 = true
				break
			}
		}
		if !loadedScope1 {
			t.Fatalf("pass 2 result.Loaded = %v, want %s/%s in closure.load", pass2Res.Loaded, probeScope(1), probeGen(1))
		}
		if got := database.factLoadCount(probeScope(1)); got != priorScope1Loads {
			t.Fatalf("pass 2 factLoadCount(%s) = %d, want %d (must be memo-skipped)", probeScope(1), got, priorScope1Loads)
		}
		pass2 := make(map[string]bool, len(database.moduleSourceRetracts[2]))
		for _, pair := range database.moduleSourceRetracts[2] {
			pass2[pair] = true
		}
		if !pass2["gen-00|repo-00"] {
			t.Fatalf("pass 2 freshly loaded gen-00|repo-00 missing from moduleSourceRetracts = %v", database.moduleSourceRetracts[2])
		}
		if pass2["gen-01|repo-01"] {
			t.Fatalf("pass 2 memo-hit gen-01|repo-01 must not retract module-source evidence: %v", database.moduleSourceRetracts[2])
		}
	})

	t.Run("secondary_memo_gate_error_preserves_load_skip_exclusion", func(t *testing.T) {
		database := newProbeDB()
		store := newProbeStore(database, 1)

		// Pass 1 seeds scope-01/gen-01's memo row under the current catalog.
		database.setPass(1)
		if _, err := store.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(1),
		); err != nil {
			t.Fatalf("pass 1 error = %v", err)
		}
		if _, ok := database.memo[probePartition(1)]; !ok {
			t.Fatalf("pass 1 did not write memo for %v", probePartition(1))
		}
		delete(database.memo, probePartition(0))

		// Pass 2 adds a remote-state read for repo-02 observed at an older
		// generation (gen-02-stale) reading a key owned by repo-01. Requesting
		// probeOwed(1) pulls scope-00/gen-00 (inbound) and scope-02/gen-02-stale
		// (remote-state) into load, while affected contains repo-02's active
		// {scope-02, gen-02} — so affected \ load is {scope-02, gen-02}.
		// Failing the memo lookup on gen-02 isolates targetedMaintenanceSkipSet's
		// secondary lookup (returning nil / SkipSetUnavailable=true) while the
		// fact loader's own memo gate still skipped scope-01/gen-01.
		key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "shared/terraform.tfstate"}
		ts := store.TargetedStore()
		ts.Backfill.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
			return relationships.TerraformRemoteStateIndex{
				Reads: []relationships.TerraformRemoteStateRead{{
					ReaderRepoID:       probeRepo(2),
					ReaderScopeID:      probeScope(2),
					ReaderGenerationID: "gen-02-stale",
					FilePath:           "data.tf",
					DataName:           "shared",
					Request:            tfstatebackend.StateKeyRequest{Key: key, ConsumerRepoID: probeRepo(2)},
				}},
				Owners: map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{
					key: {{
						Row:      tfstatebackend.TerraformBackendRow{RepoID: probeRepo(1), ScopeID: probeScope(1), CommitID: probeGen(1), BackendKind: "s3"},
						StateKey: key.StateKey,
					}},
				},
			}, nil
		}
		database.memoLookupFailOnGen = probeGen(2)
		priorScope1Loads := database.factLoadCount(probeScope(1))

		database.setPass(2)
		res, err := ts.RunDeferredRelationshipMaintenanceForPartitions(
			context.Background(), nil, nil, probeOwed(1),
		)
		if err != nil {
			t.Fatalf("pass 2 error = %v", err)
		}
		if !res.SkipSetUnavailable {
			t.Fatal("pass 2 SkipSetUnavailable = false, want true when secondary memo lookup fails")
		}
		loadedScope1 := false
		for _, p := range res.Loaded {
			if p.ScopeID == probeScope(1) && p.GenerationID == probeGen(1) {
				loadedScope1 = true
				break
			}
		}
		if !loadedScope1 {
			t.Fatalf("pass 2 result.Loaded = %v, want %s/%s in closure.load", res.Loaded, probeScope(1), probeGen(1))
		}
		if got := database.factLoadCount(probeScope(1)); got != priorScope1Loads {
			t.Fatalf("pass 2 factLoadCount(%s) = %d, want %d (must stay memo-skipped)", probeScope(1), got, priorScope1Loads)
		}
		retracts := make(map[string]bool, len(database.moduleSourceRetracts[2]))
		for _, pair := range database.moduleSourceRetracts[2] {
			retracts[pair] = true
		}
		if !retracts["gen-00|repo-00"] {
			t.Fatalf("pass 2 loaded gen-00|repo-00 missing from moduleSourceRetracts = %v", database.moduleSourceRetracts[2])
		}
		if retracts["gen-01|repo-01"] {
			t.Fatalf("pass 2 memo-hit gen-01|repo-01 retracted despite facts never being loaded (secondary skip-set failure): %v", database.moduleSourceRetracts[2])
		}
	})
}
