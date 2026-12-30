// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func collectCompletedOutcomeCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total" {
				continue
			}
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					if v, ok := dp.Attributes.Value("outcome"); ok {
						out[v.AsString()] = dp.Value
					}
				}
			}
		}
	}
	return out
}

type fakeDirtyTriggerQueue struct {
	mu           sync.Mutex
	claimed      []supplychaincore.AssetDirtyTriggerRow
	completeRes  map[string]bool
	completeErr  map[string]error
	releaseRes   map[string]bool
	releaseErr   map[string]error
	completed    []string
	released     []string
	backedOff    map[string]time.Time
	observeCount atomic.Int64
	events       []string
}

func (q *fakeDirtyTriggerQueue) ClaimAssetDirtyTriggers(_ context.Context, _ string, _ time.Time, _ time.Duration, _ int) ([]supplychaincore.AssetDirtyTriggerRow, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.claimed
	q.claimed = nil
	return out, nil
}

func (q *fakeDirtyTriggerQueue) CompleteClaimedAssetDirtyTrigger(_ context.Context, assetScopeID, claimOwner string, _ int64) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, "complete:"+assetScopeID+":"+claimOwner)
	if err := q.completeErr[assetScopeID]; err != nil {
		return false, err
	}
	q.completed = append(q.completed, assetScopeID)
	if res, ok := q.completeRes[assetScopeID]; ok {
		return res, nil
	}
	return true, nil
}

func (q *fakeDirtyTriggerQueue) ReleaseAssetDirtyTriggerClaim(_ context.Context, assetScopeID, claimOwner string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, "release:"+assetScopeID+":"+claimOwner)
	if err := q.releaseErr[assetScopeID]; err != nil {
		return false, err
	}
	q.released = append(q.released, assetScopeID)
	if res, ok := q.releaseRes[assetScopeID]; ok {
		return res, nil
	}
	return true, nil
}

func (q *fakeDirtyTriggerQueue) BackoffAssetDirtyTriggerClaim(_ context.Context, assetScopeID, _ string, until time.Time) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.events = append(q.events, "backoff:"+assetScopeID)
	if q.backedOff == nil {
		q.backedOff = map[string]time.Time{}
	}
	q.backedOff[assetScopeID] = until
	return true, nil
}

func (q *fakeDirtyTriggerQueue) ObserveAssetDirtyTriggerBacklogDepth(_ context.Context) (int64, error) {
	q.observeCount.Add(1)
	return 0, nil
}

type fakeDirtyTriggerReopener struct {
	mu          sync.Mutex
	markerOnly  map[string]bool
	markerErr   map[string]error
	outcomes    map[string]supplychaincore.FanOutReopen
	reopenErr   map[string]error
	reopenCalls []supplychaincore.FanOutOrigin
	reopenScope []string
	queueEvents *[]string
}

func (r *fakeDirtyTriggerReopener) HasOnlyManifestDependencyMarker(_ context.Context, assetScopeID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.markerErr[assetScopeID]; err != nil {
		return false, err
	}
	return r.markerOnly[assetScopeID], nil
}

func (r *fakeDirtyTriggerReopener) ReopenHolderDetailed(_ context.Context, holderScopeID string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutReopen, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queueEvents != nil {
		*r.queueEvents = append(*r.queueEvents, "reopen:"+holderScopeID)
	}
	r.reopenScope = append(r.reopenScope, holderScopeID)
	r.reopenCalls = append(r.reopenCalls, origin)
	if err := r.reopenErr[holderScopeID]; err != nil {
		return supplychaincore.FanOutReopen{}, err
	}
	if out, ok := r.outcomes[holderScopeID]; ok {
		return out, nil
	}
	return supplychaincore.FanOutReopen{Outcome: supplychaincore.FanOutReopened}, nil
}

func TestAssetDirtyTriggerConsumerSQLContract(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"skip locked":   "FOR UPDATE SKIP LOCKED",
		"lease check":   "WHERE claim_until IS NULL OR claim_until <= $2",
		"oldest first":  "ORDER BY updated_at ASC, asset_scope_id ASC",
		"outer recheck": "AND (t.claim_until IS NULL OR t.claim_until <= $2)",
	} {
		if !strings.Contains(claimAssetDirtyTriggersSQL, want) {
			t.Errorf("claim SQL missing %s (%q):\n%s", name, want, claimAssetDirtyTriggersSQL)
		}
	}
	if !strings.Contains(releaseAssetDirtyTriggerClaimSQL, "AND claim_owner = $2") {
		t.Fatalf("release SQL must fence on claim_owner:\n%s", releaseAssetDirtyTriggerClaimSQL)
	}
	if !strings.Contains(backoffAssetDirtyTriggerClaimSQL, "AND claim_owner = $2") {
		t.Fatalf("backoff SQL must fence on claim_owner:\n%s", backoffAssetDirtyTriggerClaimSQL)
	}
	for name, want := range map[string]string{
		"version fence": "AND dirty_version = $2",
		"owner fence":   "AND claim_owner = $3",
	} {
		if !strings.Contains(completeClaimedAssetDirtyTriggerCASSQL, want) {
			t.Fatalf("complete claimed SQL missing %s (%q):\n%s", name, want, completeClaimedAssetDirtyTriggerCASSQL)
		}
	}
}

func TestAssetDirtyTriggerConsumerHandlesAllOutcomesAndGuards(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 3, 18, 0, 0, 0, time.UTC)
	queue := &fakeDirtyTriggerQueue{
		claimed: []supplychaincore.AssetDirtyTriggerRow{
			{AssetScopeID: "git-repository-scope:repository:ok", DirtyVersion: 3, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "git-repository-scope:repository:bumped", DirtyVersion: 4, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "git-repository-scope:repository:marker", DirtyVersion: 1, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "git-repository-scope:repository:retired", DirtyVersion: 2, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "git-repository-scope:repository:dead", DirtyVersion: 5, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "git-repository-scope:repository:transient", DirtyVersion: 6, SourceScopeID: "vuln-intel://nvd/cve"},
			{AssetScopeID: "vuln-intel://nvd/cve", DirtyVersion: 1, SourceScopeID: "vuln-intel://nvd/cve"},
		},
		completeRes: map[string]bool{
			"git-repository-scope:repository:bumped": false,
		},
	}
	reopener := &fakeDirtyTriggerReopener{
		markerOnly: map[string]bool{
			"git-repository-scope:repository:marker": true,
		},
		outcomes: map[string]supplychaincore.FanOutReopen{
			"git-repository-scope:repository:ok":      {Outcome: supplychaincore.FanOutReopened},
			"git-repository-scope:repository:bumped":  {Outcome: supplychaincore.FanOutReplayFlagged},
			"git-repository-scope:repository:retired": {Outcome: supplychaincore.FanOutNoActiveGeneration},
			"git-repository-scope:repository:dead":    {Outcome: supplychaincore.FanOutDeadLetterSkipped, PriorFailureClass: "schema_error"},
		},
		reopenErr: map[string]error{
			"git-repository-scope:repository:transient": errors.New("connection reset"),
		},
		queueEvents: &queue.events,
	}

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-consumer-outcomes"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	var logBuf bytes.Buffer
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:           queue,
		Reopener:        reopener,
		Instruments:     inst,
		BackoffDuration: 45 * time.Second,
		Logger:          slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})),
		Now:             func() time.Time { return fixedNow },
	}
	report, err := consumer.ProcessBatch(context.Background(), "worker-a")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if report.Claimed != 7 || report.Completed != 5 || report.Requeued != 1 ||
		report.NonAssetCleared != 1 || report.ManifestMarkerDeferred != 1 ||
		report.NoActiveGeneration != 1 || report.DeadLetterSkipped != 1 || report.BackedOff != 1 {
		t.Fatalf("unexpected batch report: %+v", report)
	}
	outcomes := collectCompletedOutcomeCounts(t, reader)
	if outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued] != 1 ||
		outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost] != 0 {
		t.Fatalf("bumped-version metrics = %v, want requeued=1 lease_lost=0", outcomes)
	}
	// Verify every reopen passed CVEIDs=nil (full/unstamped pass) and never reopened marker or non-asset.
	for i, origin := range reopener.reopenCalls {
		if len(origin.CVEIDs) != 0 {
			t.Errorf("reopen[%d] (%s) passed CVEIDs=%v, want nil", i, reopener.reopenScope[i], origin.CVEIDs)
		}
		if reopener.reopenScope[i] == "git-repository-scope:repository:marker" || reopener.reopenScope[i] == "vuln-intel://nvd/cve" {
			t.Errorf("reopen called for guarded scope %q", reopener.reopenScope[i])
		}
	}
	// Verify complete strictly followed reopen with claimOwner and bumped row released immediately.
	wantSeq := []string{
		"reopen:git-repository-scope:repository:ok",
		"complete:git-repository-scope:repository:ok:worker-a",
		"reopen:git-repository-scope:repository:bumped",
		"complete:git-repository-scope:repository:bumped:worker-a",
		"release:git-repository-scope:repository:bumped:worker-a",
	}
	for i, want := range wantSeq {
		if queue.events[i] != want {
			t.Fatalf("event[%d] = %q, want %q (all=%v)", i, queue.events[i], want, queue.events)
		}
	}
	// Verify transient error did NOT complete and backed off to now+45s.
	if gotUntil, ok := queue.backedOff["git-repository-scope:repository:transient"]; !ok || !gotUntil.Equal(fixedNow.Add(45*time.Second)) {
		t.Fatalf("transient backoff = (%v, %v), want %v", gotUntil, ok, fixedNow.Add(45*time.Second))
	}
	for _, c := range queue.completed {
		if c == "git-repository-scope:repository:transient" {
			t.Fatal("transient dispatch error must not CAS-delete dirty trigger")
		}
	}
	if !strings.Contains(logBuf.String(), "manifest_marker_deferred_stage2b") {
		t.Fatalf("expected manifest_marker_deferred_stage2b log, got:\n%s", logBuf.String())
	}
}

func TestAssetDirtyTriggerConsumerReopensManifestMarkerWhenAssetOwnedEvalEnabled(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	queue := &fakeDirtyTriggerQueue{
		claimed: []supplychaincore.AssetDirtyTriggerRow{
			{AssetScopeID: "git-repository-scope:repository:marker", DirtyVersion: 2, SourceScopeID: "vuln-intel://nvd/cve"},
		},
	}
	reopener := &fakeDirtyTriggerReopener{
		markerOnly: map[string]bool{"git-repository-scope:repository:marker": true},
		outcomes:   map[string]supplychaincore.FanOutReopen{"git-repository-scope:repository:marker": {Outcome: supplychaincore.FanOutReopened}},
	}
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       queue,
		Reopener:                    reopener,
		Now:                         func() time.Time { return fixedNow },
		AssetOwnedEvaluationEnabled: true,
	}
	report, err := consumer.ProcessBatch(context.Background(), "worker-stage2b")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if report.ManifestMarkerDeferred != 0 || report.Completed != 1 || len(reopener.reopenScope) != 1 || reopener.reopenScope[0] != "git-repository-scope:repository:marker" {
		t.Fatalf("expected manifest marker scope to reopen when AssetOwnedEvaluationEnabled=true, got report=%+v reopened=%v", report, reopener.reopenScope)
	}
}

func TestAssetDirtyTriggerConsumerSuppressionTriggerReopensNonAssetSupportScope(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	demoSupScope := "vulnerability_intelligence:supply-chain-demo:debian-image"
	demoCatalogScope := "vulnerability_intelligence:supply-chain-demo:catalog-only"
	queue := &fakeDirtyTriggerQueue{
		claimed: []supplychaincore.AssetDirtyTriggerRow{
			{AssetScopeID: demoSupScope, DirtyVersion: 1, TriggerReason: supplychaincore.TriggerReasonSuppression, SourceScopeID: "operator:vulnerability_suppressions"},
			{AssetScopeID: demoCatalogScope, DirtyVersion: 2, TriggerReason: "catalog_update", SourceScopeID: "vuln-intel://osv/debian"},
			{AssetScopeID: "vuln-intel://osv/debian", DirtyVersion: 1, TriggerReason: supplychaincore.TriggerReasonSuppression, SourceScopeID: "operator:vulnerability_suppressions"},
			{AssetScopeID: "operator:vulnerability_suppressions", DirtyVersion: 1, TriggerReason: supplychaincore.TriggerReasonSuppression, SourceScopeID: "operator:vulnerability_suppressions"},
		},
	}
	reopener := &fakeDirtyTriggerReopener{
		outcomes: map[string]supplychaincore.FanOutReopen{
			demoSupScope:     {Outcome: supplychaincore.FanOutReopened},
			demoCatalogScope: {Outcome: supplychaincore.FanOutReopened},
		},
	}
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       queue,
		Reopener:                    reopener,
		Now:                         func() time.Time { return fixedNow },
		AssetOwnedEvaluationEnabled: true,
	}
	report, err := consumer.ProcessBatch(context.Background(), "worker-suppression")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if report.Claimed != 4 || report.Completed != 4 || report.NonAssetCleared != 3 {
		t.Fatalf("unexpected report = %+v, want Claimed=4 Completed=4 NonAssetCleared=3", report)
	}
	if len(reopener.reopenScope) != 1 || reopener.reopenScope[0] != demoSupScope {
		t.Fatalf("reopened = %v, want [%q] only for suppression trigger", reopener.reopenScope, demoSupScope)
	}
}

func TestAssetDirtyTriggerConsumerRunObservesBacklogDepthAndShutsDownCleanly(t *testing.T) {
	t.Parallel()

	queue := &fakeDirtyTriggerQueue{}
	reopener := &fakeDirtyTriggerReopener{}
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:        queue,
		Reopener:     reopener,
		Workers:      2,
		PollInterval: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if err := consumer.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() = %v, want DeadlineExceeded", err)
	}
	if got := queue.observeCount.Load(); got < 1 {
		t.Fatalf("ObserveAssetDirtyTriggerBacklogDepth called %d times, want >= 1", got)
	}
}

func TestAssetDirtyTriggerConsumerStaleLeaseLostDoesNotCompleteOrClobber(t *testing.T) {
	t.Parallel()

	scopeID := "git-repository-scope:repository:stale-aba"
	queue := &fakeDirtyTriggerQueue{
		claimed: []supplychaincore.AssetDirtyTriggerRow{
			{AssetScopeID: scopeID, DirtyVersion: 1, SourceScopeID: "vuln-intel://nvd/cve"},
		},
		completeRes: map[string]bool{scopeID: false},
		releaseRes:  map[string]bool{scopeID: false},
	}
	reopener := &fakeDirtyTriggerReopener{
		outcomes: map[string]supplychaincore.FanOutReopen{
			scopeID: {Outcome: supplychaincore.FanOutReopened},
		},
		queueEvents: &queue.events,
	}
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-consumer-lease-lost"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	var logBuf bytes.Buffer
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:       queue,
		Reopener:    reopener,
		Instruments: inst,
		Logger:      slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	report, err := consumer.ProcessBatch(context.Background(), "worker-expired")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if report.Completed != 0 || report.Requeued != 0 || report.LeaseLost != 1 {
		t.Fatalf("stale lease report = %+v, want Completed=0 Requeued=0 LeaseLost=1", report)
	}
	outcomes := collectCompletedOutcomeCounts(t, reader)
	if outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost] != 1 ||
		outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued] != 0 {
		t.Fatalf("stolen-lease metrics = %v, want lease_lost=1 requeued=0", outcomes)
	}
	wantSeq := []string{
		"reopen:" + scopeID,
		"complete:" + scopeID + ":worker-expired",
		"release:" + scopeID + ":worker-expired",
	}
	if len(queue.events) != len(wantSeq) {
		t.Fatalf("events = %v, want %v", queue.events, wantSeq)
	}
	for i, want := range wantSeq {
		if queue.events[i] != want {
			t.Fatalf("event[%d] = %q, want %q", i, queue.events[i], want)
		}
	}
	if !strings.Contains(logBuf.String(), "lease lost before completion") {
		t.Fatalf("expected lease-lost WARN log, got:\n%s", logBuf.String())
	}
	if _, err := CompleteClaimedAssetDirtyTrigger(context.Background(), nil, scopeID, "w", 1); err == nil {
		t.Fatal("expected error for nil database")
	}
	if _, err := CompleteClaimedAssetDirtyTrigger(context.Background(), &fake.ExecQueryer{}, scopeID, "", 1); err == nil {
		t.Fatal("expected error for empty claim_owner")
	}
	if _, err := CompleteClaimedAssetDirtyTrigger(context.Background(), &fake.ExecQueryer{}, scopeID, "w", 0); err == nil {
		t.Fatal("expected error for non-positive observedVersion")
	}
}

func TestAssetDirtyTriggerConsumerReleaseErrorDoesNotIncrementRequeued(t *testing.T) {
	t.Parallel()

	scopeID := "git-repository-scope:repository:release-err"
	queue := &fakeDirtyTriggerQueue{
		claimed: []supplychaincore.AssetDirtyTriggerRow{
			{AssetScopeID: scopeID, DirtyVersion: 2, SourceScopeID: "vuln-intel://nvd/cve"},
		},
		completeRes: map[string]bool{scopeID: false},
		releaseErr:  map[string]error{scopeID: errors.New("release failed")},
	}
	reopener := &fakeDirtyTriggerReopener{
		outcomes: map[string]supplychaincore.FanOutReopen{
			scopeID: {Outcome: supplychaincore.FanOutReopened},
		},
		queueEvents: &queue.events,
	}
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test-consumer-release-err"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	var logBuf bytes.Buffer
	consumer := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:       queue,
		Reopener:    reopener,
		Instruments: inst,
		Logger:      slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	report, err := consumer.ProcessBatch(context.Background(), "worker-rel-err")
	if err != nil {
		t.Fatalf("ProcessBatch: %v", err)
	}
	if report.Completed != 0 || report.Requeued != 0 || report.LeaseLost != 0 {
		t.Fatalf("release-error report = %+v, want Completed=0 Requeued=0 LeaseLost=0", report)
	}
	outcomes := collectCompletedOutcomeCounts(t, reader)
	if outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError] != 1 ||
		outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued] != 0 ||
		outcomes[telemetry.SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost] != 0 {
		t.Fatalf("release-error metrics = %v, want error=1 requeued=0 lease_lost=0", outcomes)
	}
	if !strings.Contains(logBuf.String(), "release after cas miss failed") {
		t.Fatalf("expected release-error WARN log, got:\n%s", logBuf.String())
	}
}

func TestAssetDirtyTriggerConsumerPropagatesStage2B1BackfillReason(t *testing.T) {
	t.Parallel()

	backfillScope := "git-repository-scope:repository:backfill-marker"
	normalScope := "git-repository-scope:repository:normal-advisory"
	newInputs := func() (*fakeDirtyTriggerQueue, *fakeDirtyTriggerReopener) {
		q := &fakeDirtyTriggerQueue{
			claimed: []supplychaincore.AssetDirtyTriggerRow{
				{
					AssetScopeID:  backfillScope,
					DirtyVersion:  1,
					TriggerReason: supplychaincore.TriggerReasonStage2B1Backfill,
					SourceScopeID: "backfill://stage2b1",
				},
				{
					AssetScopeID:  normalScope,
					DirtyVersion:  1,
					TriggerReason: "advisory",
					SourceScopeID: "vuln-intel://osv/npm",
				},
			},
		}
		r := &fakeDirtyTriggerReopener{
			markerOnly: map[string]bool{backfillScope: true},
			outcomes: map[string]supplychaincore.FanOutReopen{
				backfillScope: {Outcome: supplychaincore.FanOutReopened},
				normalScope:   {Outcome: supplychaincore.FanOutReopened},
			},
		}
		return q, r
	}

	// Phase 1 (AssetOwnedEvaluationEnabled=false): even stage2b1_backfill triggers MUST NOT
	// bypass HasOnlyManifestDependencyMarker or prematurely reopen manifest_dependency markers.
	qDisabled, rDisabled := newInputs()
	cDisabled := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       qDisabled,
		Reopener:                    rDisabled,
		AssetOwnedEvaluationEnabled: false,
	}
	repDisabled, err := cDisabled.ProcessBatch(context.Background(), "worker-phase1")
	if err != nil {
		t.Fatalf("ProcessBatch (disabled): %v", err)
	}
	if repDisabled.Completed != 2 || repDisabled.ManifestMarkerDeferred != 1 {
		t.Fatalf("disabled report = %+v, want Completed=2 ManifestMarkerDeferred=1", repDisabled)
	}
	if len(rDisabled.reopenScope) != 1 || rDisabled.reopenScope[0] != normalScope || rDisabled.reopenCalls[0].Stage2B1Backfill {
		t.Fatalf("disabled reopens = (%v, %+v), want only %s with Stage2B1Backfill=false", rDisabled.reopenScope, rDisabled.reopenCalls, normalScope)
	}

	// Phase 2 (AssetOwnedEvaluationEnabled=true): marker-only backfill scope reopens with Stage2B1Backfill=true.
	qEnabled, rEnabled := newInputs()
	cEnabled := SupplyChainImpactAssetDirtyTriggerConsumer{
		Queue:                       qEnabled,
		Reopener:                    rEnabled,
		AssetOwnedEvaluationEnabled: true,
	}
	repEnabled, err := cEnabled.ProcessBatch(context.Background(), "worker-stage2b1")
	if err != nil {
		t.Fatalf("ProcessBatch (enabled): %v", err)
	}
	if repEnabled.Completed != 2 || repEnabled.ManifestMarkerDeferred != 0 {
		t.Fatalf("enabled report = %+v, want Completed=2 ManifestMarkerDeferred=0", repEnabled)
	}
	if len(rEnabled.reopenCalls) != 2 {
		t.Fatalf("enabled reopenCalls = %d, want 2", len(rEnabled.reopenCalls))
	}
	if !rEnabled.reopenCalls[0].Stage2B1Backfill || rEnabled.reopenCalls[1].Stage2B1Backfill {
		t.Fatalf("Stage2B1Backfill flags = [%v, %v], want [true, false]",
			rEnabled.reopenCalls[0].Stage2B1Backfill, rEnabled.reopenCalls[1].Stage2B1Backfill)
	}
}
