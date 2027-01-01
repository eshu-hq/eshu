// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

// #11728 family 1b: the partition-scoped pass publishes partition memo rows
// (write.go, PublishDeferredBackfillPartitions) before its reopen transaction
// (ReopenTargetedMaintenanceWorkItems). A failure between the two used to
// leave a memo hit and no record of the replay: the targeted retry and every
// later whole pass memo-skipped it. The targeted pass now owes its replays
// through the whole pass's owed seam: site B in each evidence batch
// transaction, site A on the autocommit handle before the memo publish, and
// the reopen transaction clears the owed rows of the partitions it replays.
// The whole pass's wave replays whatever stays owed
// (ingestion_reopen_targeted_owed_test.go in the root package).

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

var probeNow = time.Date(2026, time.November, 29, 12, 0, 0, 0, time.UTC)

// newProbeStore builds the root store over database with the given batch
// size and one worker, so batches commit in repository order.
func newProbeStore(database *probeDB, batchSize int) pgingestion.IngestionStore {
	store := pgingestion.NewIngestionStoreWithMaintenanceConfig(database, batchSize, 1)
	store.Now = func() time.Time { return probeNow }
	return store
}

func probeOwed(partitions ...int) []pgingestion.OwedPartition {
	owed := make([]pgingestion.OwedPartition, 0, len(partitions))
	for _, i := range partitions {
		owed = append(owed, pgingestion.OwedPartition{ScopeID: probeScope(i), GenerationID: probeGen(i)})
	}
	return owed
}

// runProbePass runs targeted pass n over owed and fails the test unless its
// error matches wantErr.
func runProbePass(t *testing.T, store pgingestion.IngestionStore, database *probeDB, n int, wantErr bool, logs *logging.Buffer, owed []pgingestion.OwedPartition) {
	t.Helper()
	database.setPass(n)
	_, err := store.RunDeferredRelationshipMaintenanceForPartitions(context.Background(), nil, nil, owed)
	if wantErr && err == nil {
		t.Fatalf("pass %d error = nil, want the injected failure\nlogs:\n%s", n, logs.String())
	}
	if !wantErr && err != nil {
		t.Fatalf("pass %d error = %v\nunknown=%v\nlogs:\n%s", n, err, database.unknown, logs.String())
	}
}

func reopenedIn(database *probeDB, pass int) map[string]bool {
	database.mu.Lock()
	defer database.mu.Unlock()
	out := map[string]bool{}
	for _, id := range database.reopened[pass] {
		out[id] = true
	}
	return out
}

// TestTargetedPassOwesReplayBeforeMemoPublish pins site A's order: the first
// owed insert of a targeted pass precedes its first memo upsert, and a
// failing owed insert stops the pass before any memo or phase row.
func TestTargetedPassOwesReplayBeforeMemoPublish(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	database := newProbeDB()
	store := newProbeStore(database, 0)
	runProbePass(t, store, database, 1, false, logs, probeOwed(0))
	firstOwed, firstMemo := -1, -1
	for i, event := range database.events[1] {
		if firstOwed < 0 && event == "owed_insert_autocommit" {
			firstOwed = i
		}
		if firstMemo < 0 && event == "memo_upsert" {
			firstMemo = i
		}
	}
	if firstOwed < 0 || firstMemo < 0 || firstOwed > firstMemo {
		t.Fatalf("first site A owed insert at %d, first memo upsert at %d; want an owed insert before any memo\nevents=%v",
			firstOwed, firstMemo, database.events[1])
	}

	failing := newProbeDB()
	failingStore := newProbeStore(failing, 0)
	failing.failOwedAutocommitPass = 1
	runProbePass(t, failingStore, failing, 1, true, logs, probeOwed(0))
	if len(failing.memo) != 0 || len(failing.phase) != 0 || len(failing.reopened[1]) != 0 {
		t.Fatalf("site A failure left memo=%d phase=%d reopened=%d, want 0, 0 and 0",
			len(failing.memo), len(failing.phase), len(failing.reopened[1]))
	}
}

// TestTargetedPassReopenFailureLeavesReplayOwed is the #11728 targeted probe
// turned into a contract. Pass 1 publishes the memo and phase rows of its
// affected partitions and then fails the reopen transaction. The owed rows
// written before the publish survive the rollback. The targeted retry (pass
// 2) sees the owed partition as a memo hit with no new evidence and gates it
// out, so it must leave the owed rows for the whole pass's wave to replay.
func TestTargetedPassReopenFailureLeavesReplayOwed(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	database := newProbeDB()
	store := newProbeStore(database, 0)
	owed := probeOwed(0)

	database.failReopenPass = 1
	runProbePass(t, store, database, 1, true, logs, owed)
	if got := len(database.reopened[1]); got != 0 {
		t.Fatalf("failed pass 1 committed %d reopens, want 0", got)
	}
	if database.inserted[1] == 0 {
		t.Fatalf("pass 1 inserted no evidence; the window needs new evidence\nlogs:\n%s", logs.String())
	}
	if _, ok := database.memo[probePartition(0)]; !ok {
		t.Fatalf("pass 1 published no memo row for the owed partition; the window never opened\nlogs:\n%s", logs.String())
	}
	if !database.isOwed(probePartition(0)) {
		t.Fatalf("owed rows after the failed pass 1: dm=%v ci=%v; want partition 0 owed in both domains (its memo committed, its reopen rolled back)",
			database.owedPartitions("deployment_mapping"), database.owedPartitions("code_import_repo_edge"))
	}

	runProbePass(t, store, database, 2, false, logs, owed)
	if reopened := reopenedIn(database, 2); reopened["wi-dm-00"] || reopened["wi-ci-00"] {
		t.Fatalf("pass 2 reopened %v; a memo hit with no new evidence is gated out of the targeted reopen", database.reopened[2])
	}
	if !database.isOwed(probePartition(0)) {
		t.Fatalf("pass 2 cleared the owed rows of partition 0 without replaying it: dm=%v ci=%v",
			database.owedPartitions("deployment_mapping"), database.owedPartitions("code_import_repo_edge"))
	}
}

// TestTargetedPassSuccessClearsOwedRows is the replay-cost proof: a
// successful targeted pass owes its changed partitions (site A and site B)
// and clears every one of them in its own reopen transaction, so it leaves no
// owed row for a whole pass to replay again. A following pass over the
// unchanged corpus sends no owed statement at all.
func TestTargetedPassSuccessClearsOwedRows(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	database := newProbeDB()
	store := newProbeStore(database, 0)
	owed := probeOwed(0)

	runProbePass(t, store, database, 1, false, logs, owed)
	if got := database.owedStatements(1); got == 0 {
		t.Fatalf("pass 1 sent no owed statement; the targeted pass must owe its replays before the memo publish\nevents=%v", database.events[1])
	}
	reopened := reopenedIn(database, 1)
	for _, id := range []string{"wi-dm-00", "wi-ci-00"} {
		if !reopened[id] {
			t.Fatalf("pass 1 reopened %v, never %s", database.reopened[1], id)
		}
	}
	if got := len(database.owed); got != 0 {
		t.Fatalf("owed rows after a successful targeted pass = %d (dm=%v ci=%v), want 0",
			got, database.owedPartitions("deployment_mapping"), database.owedPartitions("code_import_repo_edge"))
	}

	// The completion line carries site A's partitions (#11728 family 1b).
	if got := completedOwedRecorded(logs.String()); len(got) != 1 || got[0] == "0" {
		t.Fatalf("pass 1 completion owed_recorded = %v, want one nonzero value\nlogs:\n%s", got, logs.String())
	}
	offset := logs.Len()

	runProbePass(t, store, database, 2, false, logs, owed)
	if got := database.owedStatements(2); got != 0 {
		t.Fatalf("unchanged pass 2 sent %d owed statements, want 0 (events=%v)", got, database.events[2])
	}
	if got := completedOwedRecorded(logs.String()[offset:]); len(got) != 1 || got[0] != "0" {
		t.Fatalf("unchanged pass 2 completion owed_recorded = %v, want [0]", got)
	}
}

var completedOwedRecordedLine = regexp.MustCompile(`deferred_backfill_targeted_completed outcome=completed .* owed_recorded=(\d+) owed_seconds=[0-9.]+ duration_s=`)

// completedOwedRecorded returns the owed_recorded value of every completed
// targeted pass line in text.
func completedOwedRecorded(text string) []string {
	var out []string
	for _, match := range completedOwedRecordedLine.FindAllStringSubmatch(text, -1) {
		out = append(out, match[1])
	}
	return out
}

// TestTargetedPassBatchFailureAfterEvidenceCommitLeavesReplayOwed is site B.
// Partition 1 is a memo hit. A fact of the owed, memo-miss partition 2 gives
// it new evidence. With one repository per batch, batch 1 (repo-01) commits
// that evidence row and batch 2 (repo-02) fails, so neither site A nor the
// publish nor the reopen runs. The retry sees partition 1 as a memo hit whose
// evidence is already present (zero inserted rows) and gates it out: only an
// owed row committed with the evidence keeps its replay.
func TestTargetedPassBatchFailureAfterEvidenceCommitLeavesReplayOwed(t *testing.T) {
	logs := logging.CaptureStandardLogger(t)
	database := newProbeDB()
	store := newProbeStore(database, 1)
	runProbePass(t, store, database, 1, false, logs, probeOwed(0, 1, 2))
	if len(database.memo) != probeCorpusSize || len(database.owed) != 0 {
		t.Fatalf("settled state memo=%d owed=%d, want %d and 0", len(database.memo), len(database.owed), probeCorpusSize)
	}

	delete(database.memo, probePartition(2))
	database.extraFacts[probeScope(2)] = [][]any{probeContentFact("fact-cross-02", 2, probeRepo(1), 0)}
	database.failBeginPass, database.failBeginOrdinal = 2, 2
	runProbePass(t, store, database, 2, true, logs, probeOwed(2))
	if database.inserted[2] == 0 {
		t.Fatalf("pass 2 inserted no evidence; batch 1 must commit the cross-partition row\nlogs:\n%s", logs.String())
	}
	if _, ok := database.memo[probePartition(2)]; ok {
		t.Fatalf("pass 2 published a memo row after a failed batch")
	}
	if !database.isOwed(probePartition(1)) {
		t.Fatalf("owed rows after the failed batch pass: dm=%v ci=%v; want partition 1 owed in both domains (its new evidence committed in batch 1)",
			database.owedPartitions("deployment_mapping"), database.owedPartitions("code_import_repo_edge"))
	}

	runProbePass(t, store, database, 3, false, logs, probeOwed(2))
	if !database.isOwed(probePartition(1)) {
		t.Fatalf("retry cleared partition 1's owed rows although its memo hit gated it out: dm=%v ci=%v",
			database.owedPartitions("deployment_mapping"), database.owedPartitions("code_import_repo_edge"))
	}
}

func TestTargetedPassWiresArgoCDScopeIndexInstruments(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	database := newProbeDB()
	store := newProbeStore(database, 4)
	database.phase[probePartition(0)] = struct{}{}
	database.phase[probePartition(1)] = struct{}{}
	database.phase[probePartition(2)] = struct{}{}
	// Add an ArgoCD ApplicationSet fact on partition 0 referencing repo-01 so
	// targeted closure invokes backfill.LoadArgoCDGeneratorConfigFacts.
	argoPayload := fmt.Sprintf(
		`{"repo_id":%q,"content_path":"apps/appset.yaml","content_body":"apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nspec:\n  generators:\n    - git:\n        repoURL: https://github.com/org/svc-01-repo.git\n        files:\n          - path: apps/*/config.yaml","parsed_file_data":{"argocd_applicationsets":[{"name":"appset","generator_source_repos":"https://github.com/org/svc-01-repo.git","generator_source_paths":"apps/*/config.yaml"}]}}`,
		probeRepo(0),
	)
	database.extraFacts[probeScope(0)] = [][]any{{
		"fact-argo-0", probeScope(0), probeGen(0), "content", "stable-argo-0", "v1", "git",
		int64(1), "high", "git", "src-argo-0", "", "", time.Unix(0, 0).UTC(), false, []byte(argoPayload),
	}}
	database.setPass(1)
	if _, err := store.RunDeferredRelationshipMaintenanceForPartitions(context.Background(), nil, inst, probeOwed(0)); err != nil {
		t.Fatalf("RunDeferredRelationshipMaintenanceForPartitions: %v", err)
	}
	if len(database.unknown) != 0 {
		t.Fatalf("unknown queries: %v", database.unknown)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	var genCfgHits int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_argocd_manifest_scope_index_lookups_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				op, _ := dp.Attributes.Value(attribute.Key("operation"))
				res, _ := dp.Attributes.Value(attribute.Key("result"))
				if op.AsString() == "generator_config" && res.AsString() == "index_hit" {
					genCfgHits += dp.Value
				}
			}
		}
	}
	if genCfgHits == 0 {
		t.Fatal("expected generator_config index_hit counter > 0 from targeted pass")
	}
}
