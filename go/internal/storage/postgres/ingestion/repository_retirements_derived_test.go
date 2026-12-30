// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The derived-scope fixtures spell the wire form on purpose: they are the value
// the planner writes, so a drifted production constant fails here.
const (
	derivedTestRepoID       = "repository:r_0000000a"
	derivedTestScopeID      = "go-reachability://repository:r_0000000a"
	derivedTestFairnessKey  = "scanner_worker:inst-1:go_reachability"
	derivedTestGenerationID = "derived-gen-1"
)

func derivedTestScope() scope.IngestionScope {
	return scope.IngestionScope{
		ScopeID:       derivedTestScopeID,
		SourceSystem:  "scanner_worker",
		ScopeKind:     scope.KindScannerWorker,
		CollectorKind: scope.CollectorScannerWorker,
		PartitionKey:  derivedTestFairnessKey,
	}
}

func derivedTestGeneration() scope.ScopeGeneration {
	now := time.Date(2026, time.November, 5, 12, 0, 0, 0, time.UTC)
	return scope.ScopeGeneration{
		GenerationID: derivedTestGenerationID,
		ScopeID:      derivedTestScopeID,
		ObservedAt:   now,
		IngestedAt:   now,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKindSnapshot,
	}
}

// derivedTestStream yields one fact and closes, so a refused commit must drain
// a real stream rather than a nil one.
func derivedTestStream() chan facts.Envelope {
	stream := make(chan facts.Envelope, 1)
	stream <- facts.Envelope{
		FactID: "derived-fact", ScopeID: derivedTestScopeID, GenerationID: derivedTestGenerationID,
		FactKind: "vulnerability.go_module_evidence", StableFactKey: "derived-fact",
		ObservedAt: time.Date(2026, time.November, 5, 12, 0, 0, 0, time.UTC),
		Payload:    map[string]any{"repository_id": derivedTestRepoID},
	}
	close(stream)
	return stream
}

// sharedBarrierKeys returns the shared advisory keys a commit took, in order.
func sharedBarrierKeys(tx *fakeTx) []string {
	var keys []string
	for _, call := range tx.execs {
		if call.query == lockstore.DeferredMaintenancePartitionedSharedLockSQL {
			keys = append(keys, call.args[1].(string))
		}
	}
	return keys
}

func txIssuedUpsert(tx *fakeTx) bool {
	for _, call := range tx.queries {
		if call.query == upsertIngestionScopeQuery {
			return true
		}
	}
	return false
}

// TestDerivedCommitRefusedWhileParentRetiresOrRetired is the #10054 commit gate:
// a claimed scan that lands after its repository was marked must not recreate
// the derived scope. Its partition key is the planner's fairness key, so the
// folded scope gate cannot see the tombstone: the parent must come from the
// scope id. A complete tombstone refuses too, because only the repository's own
// commit may readmit it.
func TestDerivedCommitRefusedWhileParentRetiresOrRetired(t *testing.T) {
	t.Parallel()

	for _, state := range []string{retirementstore.RetirementStatePending, retirementstore.RetirementStateBlocked, retirementstore.RetirementStateComplete} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()

			tx := &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{{state}}}}}
			database := &fakeTransactionalDB{tx: tx}
			stream := derivedTestStream()
			err := NewIngestionStore(database).CommitScopeGeneration(
				context.Background(), derivedTestScope(), derivedTestGeneration(), stream)
			if err != nil {
				t.Fatalf("CommitScopeGeneration = %v, want the nil refusal", err)
			}
			if !tx.rolledBack || tx.committed {
				t.Fatalf("rolledBack = %v committed = %v, want a rollback and no commit", tx.rolledBack, tx.committed)
			}
			if txIssuedUpsert(tx) {
				t.Fatal("a refused derived commit issued the scope upsert")
			}
			if len(tx.queries) == 0 || tx.queries[0].args[0] != derivedTestRepoID {
				t.Fatalf("first read = %+v, want the tombstone read keyed by the parent repository", tx.queries)
			}
			for _, call := range tx.execs {
				if strings.Contains(call.query, "readmitted_at") {
					t.Fatalf("derived commit stamped a readmission: %s", call.query)
				}
			}
			if _, open := <-stream; open {
				t.Fatal("the refused commit left the fact stream undrained")
			}
		})
	}
}

// TestDerivedCommitAdmittedWithNoOpenTombstone proves a scan of a live repository
// commits, and that the open-tombstone read precedes the scope upsert.
func TestDerivedCommitAdmittedWithNoOpenTombstone(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{}}}}
	database := &fakeTransactionalDB{tx: tx}
	err := NewIngestionStore(database).CommitScopeGeneration(
		context.Background(), derivedTestScope(), derivedTestGeneration(), nil)
	if err != nil {
		t.Fatalf("CommitScopeGeneration: %v", err)
	}
	if !tx.committed {
		t.Fatal("an admitted derived commit did not commit")
	}
	if !txIssuedUpsert(tx) {
		t.Fatal("an admitted derived commit skipped the scope upsert")
	}
	if len(tx.queries) == 0 || tx.queries[0].query == upsertIngestionScopeQuery {
		t.Fatal("the scope upsert ran before the open-tombstone read")
	}
}

// TestDerivedCommitTakesParentBarrierInSortedOrder proves the fence, which holds
// the parent's exclusive key, waits for an in-flight first scan whose scope row
// it cannot see yet. Keys sort so a maintenance leader taking exclusive keys in
// sorted order cannot deadlock with this commit.
func TestDerivedCommitTakesParentBarrierInSortedOrder(t *testing.T) {
	t.Parallel()

	tx := &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{}}}}
	database := &fakeTransactionalDB{tx: tx}
	if err := NewIngestionStore(database).CommitScopeGeneration(
		context.Background(), derivedTestScope(), derivedTestGeneration(), nil); err != nil {
		t.Fatalf("CommitScopeGeneration: %v", err)
	}
	got := sharedBarrierKeys(tx)
	if len(got) != 2 || got[0] != derivedTestRepoID || got[1] != derivedTestFairnessKey {
		t.Fatalf("shared barrier keys = %v, want [%s %s]", got, derivedTestRepoID, derivedTestFairnessKey)
	}
}

// TestRepositoryCommitKeepsOneBarrierAndNoExtraRead pins that a scope outside the
// derived family sends exactly the statements it sent before: no second key and
// no tombstone read ahead of the folded gate.
func TestRepositoryCommitKeepsOneBarrierAndNoExtraRead(t *testing.T) {
	t.Parallel()

	for _, scopeID := range []string{
		"git-repository-scope:repository:r_0000000a",
		"xgo-reachability://repository:r_0000000a",
		"go-reachability:/repository:r_0000000a",
		"go-reachability://",
	} {
		t.Run(scopeID, func(t *testing.T) {
			t.Parallel()

			tx := &fakeTx{}
			database := &fakeTransactionalDB{tx: tx}
			scopeValue := testRetiringScopeValue()
			scopeValue.ScopeID = scopeID
			generation := testRetiringScopeGeneration()
			generation.ScopeID = scopeID
			if err := NewIngestionStore(database).CommitScopeGeneration(
				context.Background(), scopeValue, generation, nil); err != nil {
				t.Fatalf("CommitScopeGeneration: %v", err)
			}
			if got := sharedBarrierKeys(tx); len(got) != 1 || got[0] != scopeValue.PartitionKey {
				t.Fatalf("shared barrier keys = %v, want only the partition key", got)
			}
			if len(tx.queries) == 0 || tx.queries[0].query != upsertIngestionScopeQuery {
				t.Fatalf("first statement is not the folded upsert: %+v", tx.queries)
			}
		})
	}
}

func TestDerivedParentRepoIDIsExact(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		scopeID string
		want    string
		ok      bool
	}{
		{derivedTestScopeID, derivedTestRepoID, true},
		{"go-reachability://repository:r_0000000a0", "repository:r_0000000a0", true},
		{"go-reachability://", "", false},
		{"go-reachability:/repository:r_0000000a", "", false},
		{"xgo-reachability://repository:r_0000000a", "", false},
		{"GO-REACHABILITY://repository:r_0000000a", "", false},
		{"git-repository-scope:repository:r_0000000a", "", false},
		{derivedTestFairnessKey, "", false},
		{"", "", false},
	} {
		got, ok := derivedParentRepoID(tt.scopeID)
		if got != tt.want || ok != tt.ok {
			t.Errorf("derivedParentRepoID(%q) = %q, %v, want %q, %v", tt.scopeID, got, ok, tt.want, tt.ok)
		}
	}
}

func TestDerivedPrefixMatchesScannerComponent(t *testing.T) {
	t.Parallel()

	source, err := os.ReadFile(filepath.Join("..", "..", "collector", "scannercomponent", "go_reachability.go"))
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("scannercomponent has no Go reachability scope yet (#10027)")
	}
	if err != nil {
		t.Fatalf("read scannercomponent source: %v", err)
	}
	want := fmt.Sprintf("GoReachabilityScopePrefix = %q", goReachabilityScopePrefix)
	if !strings.Contains(string(source), want) {
		t.Fatalf("scannercomponent no longer declares %s: the purge would miss every derived scope", want)
	}
}

func derivedTestCounter(t *testing.T, reader *sdkmetric.ManualReader, name string) map[string]int64 {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	totals := map[string]int64{}
	for _, scoped := range collected.ScopeMetrics {
		for _, m := range scoped.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is %T, want an int64 sum", name, m.Data)
			}
			for _, point := range sum.DataPoints {
				outcome, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome))
				totals[outcome.AsString()] += point.Value
			}
		}
	}
	return totals
}

func derivedTestInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	instruments, err := telemetry.NewInstruments(provider.Meter("derived-test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	return instruments, reader
}

// TestDerivedCommitRefusalCountsAndNamesTheParent proves the two signals of a
// refusal, which otherwise reports success to the claim: the counter by closed
// outcome, and a WARN naming the repository rather than the fairness key.
func TestDerivedCommitRefusalCountsAndNamesTheParent(t *testing.T) {
	t.Parallel()

	for state, wantOutcome := range map[string]string{
		retirementstore.RetirementStatePending:  derivedCommitOutcomeRetiring,
		retirementstore.RetirementStateComplete: derivedCommitOutcomeRetired,
	} {
		instruments, reader := derivedTestInstruments(t)
		var logged bytes.Buffer
		tx := &fakeTx{queryResponses: []queueFakeRows{{rows: [][]any{{state}}}}}
		store := NewIngestionStore(&fakeTransactionalDB{tx: tx})
		store.Instruments = instruments
		store.Logger = slog.New(slog.NewJSONHandler(&logged, nil))
		if err := store.CommitScopeGeneration(context.Background(), derivedTestScope(), derivedTestGeneration(), nil); err != nil {
			t.Fatalf("CommitScopeGeneration(%s): %v", state, err)
		}
		totals := derivedTestCounter(t, reader, "eshu_dp_repository_retirement_derived_commits_refused_total")
		if totals[wantOutcome] != 1 || len(totals) != 1 {
			t.Fatalf("refused counter for %s = %v, want %s:1", state, totals, wantOutcome)
		}
		if !strings.Contains(logged.String(), `"repo_id":"`+derivedTestRepoID+`"`) {
			t.Fatalf("refusal log does not name the parent repository:\n%s", logged.String())
		}
		if !strings.Contains(logged.String(), `"outcome":"repository_`+wantOutcome+`"`) {
			t.Fatalf("refusal WARN outcome for %s = %s, want repository_%s:\n%s", state, logged.String(), wantOutcome, logged.String())
		}
		if !strings.Contains(logged.String(), `"msg":"repository ingest refused: `+wantOutcome+`"`) {
			t.Fatalf("refusal WARN message for %s does not name %s:\n%s", state, wantOutcome, logged.String())
		}
	}
}

func TestRetirementPlanSeedKeepsDecoyRows(t *testing.T) {
	t.Parallel()

	seed := strings.Join(retirementPlanSeedStatements("repository:r_00001000"), "\n")
	for _, want := range []string{
		"plan-decoy-gen-", "plan-decoy-fact-", "VACUUM (ANALYZE) fact_records",
	} {
		if !strings.Contains(seed, want) {
			t.Fatalf("plan seed missing decoy marker %q", want)
		}
	}
}
