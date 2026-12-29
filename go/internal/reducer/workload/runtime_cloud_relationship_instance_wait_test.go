// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
	"github.com/eshu-hq/eshu/go/internal/reducer/workloadinstance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// usesWaitLedger is an in-memory crossscope.ReadinessWaitLedger.
type usesWaitLedger struct {
	rows    map[string]crossscope.ReadinessWait
	upserts int
}

func (l *usesWaitLedger) GetReadinessWait(_ context.Context, scopeID string, domain reducercontract.Domain) (crossscope.ReadinessWait, bool, error) {
	row, ok := l.rows[scopeID+"|"+string(domain)]
	return row, ok, nil
}

func (l *usesWaitLedger) UpsertReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	l.upserts++
	key := wait.ScopeID + "|" + string(wait.Domain)
	if existing, ok := l.rows[key]; ok {
		// The store's anchor_epoch fence: drop a lower epoch, keep the
		// earlier anchor at an equal epoch.
		if wait.AnchorEpoch < existing.AnchorEpoch {
			return nil
		}
		if wait.AnchorEpoch == existing.AnchorEpoch && existing.FirstDeferredAt.Before(wait.FirstDeferredAt) {
			wait.FirstDeferredAt = existing.FirstDeferredAt
		}
		wait.RowVersion = existing.RowVersion + 1
	} else {
		wait.RowVersion = 0
	}
	wait.ClearedAt = time.Time{}
	l.rows[key] = wait
	return nil
}

func (l *usesWaitLedger) ClearReadinessWait(_ context.Context, wait crossscope.ReadinessWait) error {
	key := wait.ScopeID + "|" + string(wait.Domain)
	existing, ok := l.rows[key]
	// The store's clear fence: the read epoch and row version must both
	// still match.
	if !ok || existing.AnchorEpoch != wait.AnchorEpoch || existing.RowVersion != wait.RowVersion {
		return nil
	}
	l.rows[key] = crossscope.ReadinessWait{
		ScopeID: wait.ScopeID, Domain: wait.Domain, FirstDeferredAt: wait.ClearedAt,
		AnchorEpoch: existing.AnchorEpoch + 1, RowVersion: existing.RowVersion + 1,
		CommittedGenerationID:   wait.CommittedGenerationID,
		CommittedCycleStartedAt: wait.CommittedCycleStartedAt, ClearedAt: wait.ClearedAt, UpdatedAt: wait.ClearedAt,
	}
	return nil
}

func requireInstancesNotReady(t *testing.T, err error) {
	t.Helper()
	var classified interface {
		Retryable() bool
		FailureClass() string
	}
	if err == nil || !errors.As(err, &classified) || !classified.Retryable() ||
		classified.FailureClass() != workloadinstance.NotReadyFailureClass {
		t.Fatalf("Handle() error = %v, want the retryable %s defer", err, workloadinstance.NotReadyFailureClass)
	}
}

// scopedWaitAnchors models the post-resolution row state (#5385): the
// extractor rows reaching the wait carry converged repository-scoped ids, so
// the ledger freezes keys the cheap poll can replay. Handle-form rows take
// the full-evaluation fallback instead (see TestWaitPollFallsBackOnHandleFormAnchors).
var (
	scopedWaitProdAnchor  = workloadinstance.Anchor{WorkloadID: "workload:repository:r_app:app", Environment: "prod"}
	scopedWaitStageAnchor = workloadinstance.Anchor{WorkloadID: "workload:repository:r_app:app", Environment: "stage"}
)

func scopedWaitRoleEnvelope(factID, environment string) facts.Envelope {
	return workloadCloudAWSResourceEnvelope(factID, map[string]any{
		"arn":                 "arn:aws:iam::123456789012:role/app-role",
		"resource_id":         "arn:aws:iam::123456789012:role/app-role",
		"resource_type":       "aws_iam_role",
		"name":                "app-role",
		"account_id":          "123456789012",
		"region":              "us-east-1",
		"service_kind":        "iam",
		"correlation_anchors": []any{"arn:aws:iam::123456789012:role/app-role"},
		"workload_id":         "workload:repository:r_app:app",
		"environment":         environment,
		"attributes":          map[string]any{},
	})
}

func scopedWaitHandler(
	lookup workloadinstance.ExistenceLookup,
	writer *recordingWorkloadCloudRelationshipWriter,
) WorkloadCloudRelationshipMaterializationHandler {
	return WorkloadCloudRelationshipMaterializationHandler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			scopedWaitRoleEnvelope("fact-prod", "prod"),
			scopedWaitRoleEnvelope("fact-stage", "stage"),
		}},
		EdgeWriter:                writer,
		ReadinessLookup:           readyLookup(true, true),
		WorkloadInstanceExistence: lookup,
	}
}

// TestWorkloadCloudRelationshipCommitsBeforeWaitingOnInstances is §4.5 item 7
// for USES: the first evaluation commits every row (the missing stage anchor
// is a MATCH no-op) and then defers; an unchanged poll touches neither the
// graph nor the fact store; once the stage instance exists the next
// evaluation re-commits once and clears the ledger.
func TestWorkloadCloudRelationshipCommitsBeforeWaitingOnInstances(t *testing.T) {
	t.Parallel()
	clock := time.Date(2026, time.September, 19, 9, 0, 0, 0, time.UTC)
	ledger := &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
	lookup := &fakeWorkloadInstanceExistence{existing: map[workloadinstance.Anchor]struct{}{scopedWaitProdAnchor: {}}}
	first := &recordingWorkloadCloudRelationshipWriter{}
	handler := scopedWaitHandler(lookup, first)
	handler.ReadinessWaits = ledger
	handler.Now = func() time.Time { return clock }
	factLoader := handler.FactLoader.(*stubFactLoader)
	intent := instanceReadinessIntent(clock)

	result, err := handler.Handle(context.Background(), intent)
	requireInstancesNotReady(t, err)
	if first.writeCalls != 1 || len(first.writtenRows) != 2 || first.retractCalls != 1 {
		t.Fatalf("first evaluation: writes %d rows %d retracts %d, want the commit (1/2/1) before the defer",
			first.writeCalls, len(first.writtenRows), first.retractCalls)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("deferred Result = %+v, want the zero result that accompanies a retryable error", result)
	}

	clock = clock.Add(30 * time.Second)
	poll := &recordingWorkloadCloudRelationshipWriter{}
	handler.EdgeWriter = poll
	loads := factLoader.calls
	_, err = handler.Handle(context.Background(), intent)
	requireInstancesNotReady(t, err)
	if poll.writeCalls != 0 || poll.retractCalls != 0 || factLoader.calls != loads {
		t.Fatalf("unchanged poll: writes %d retracts %d fact loads %d, want 0/0/0",
			poll.writeCalls, poll.retractCalls, factLoader.calls-loads)
	}

	clock = clock.Add(30 * time.Second)
	lookup.existing = map[workloadinstance.Anchor]struct{}{scopedWaitProdAnchor: {}, scopedWaitStageAnchor: {}}
	resolved := &recordingWorkloadCloudRelationshipWriter{}
	handler.EdgeWriter = resolved
	result, err = handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() after the instance appeared error = %v", err)
	}
	if resolved.writeCalls != 1 || len(resolved.writtenRows) != 2 || result.CanonicalWrites != 2 {
		t.Fatalf("resolve re-commit: writes %d rows %d CanonicalWrites %d, want one re-commit of 2",
			resolved.writeCalls, len(resolved.writtenRows), result.CanonicalWrites)
	}
	for key, row := range ledger.rows {
		if !row.Cleared() || row.MissingCount != 0 {
			t.Fatalf("ledger row %s = %+v, want a cleared tombstone once nothing is missing", key, row)
		}
	}
}

// TestWorkloadCloudRelationshipInstanceWaitSettlesAcrossGenerations is the
// R2-F1 closing shape for USES at the handler: the anchor survives gen-2's
// supersession, the wait settles once at anchor+MaxWait (abandoned = 1), and
// gen-3 with the same missing anchor commits at its first claim without
// another deferred count.
func TestWorkloadCloudRelationshipInstanceWaitSettlesAcrossGenerations(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	instruments, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	start := time.Date(2026, time.September, 19, 9, 0, 0, 0, time.UTC)
	clock := start
	lookup := &fakeWorkloadInstanceExistence{existing: map[workloadinstance.Anchor]struct{}{prodAnchor: {}}}
	handler := instanceReadinessHandler(lookup, &recordingWorkloadCloudRelationshipWriter{})
	handler.ReadinessWaits = &usesWaitLedger{rows: map[string]crossscope.ReadinessWait{}}
	handler.ReadinessMaxWait = 10 * time.Minute
	handler.Instruments = instruments
	handler.Now = func() time.Time { return clock }

	gen := func(id string, cycle time.Time) reducercontract.Intent {
		intent := instanceReadinessIntent(cycle)
		intent.GenerationID = id
		return intent
	}
	_, err = handler.Handle(context.Background(), gen("gen-1", start))
	requireInstancesNotReady(t, err)
	clock = start.Add(6 * time.Minute)
	gen2 := gen("gen-2", clock)
	_, err = handler.Handle(context.Background(), gen2)
	requireInstancesNotReady(t, err)
	clock = start.Add(10 * time.Minute)
	if _, err := handler.Handle(context.Background(), gen2); err != nil {
		t.Fatalf("gen-2 at anchor+MaxWait error = %v, want the wait to settle", err)
	}
	deferred := usesWaitSum(t, reader, crossscope.ReadinessWaitDeferred)
	if got := usesWaitSum(t, reader, crossscope.ReadinessWaitAbandoned); got != 1 {
		t.Fatalf("abandoned = %d, want 1", got)
	}
	clock = start.Add(40 * time.Minute)
	gen3 := &recordingWorkloadCloudRelationshipWriter{}
	handler.EdgeWriter = gen3
	if _, err := handler.Handle(context.Background(), gen("gen-3", clock)); err != nil {
		t.Fatalf("gen-3 first claim error = %v, want success on the settled set", err)
	}
	if gen3.writeCalls != 1 || usesWaitSum(t, reader, crossscope.ReadinessWaitDeferred) != deferred ||
		usesWaitSum(t, reader, crossscope.ReadinessWaitSettledMissing) != 1 {
		t.Fatalf("gen-3: writes %d, want a commit counted as settled_missing with deferred unchanged", gen3.writeCalls)
	}
}

func usesWaitSum(t *testing.T, reader *sdkmetric.ManualReader, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var total int64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "eshu_dp_reducer_readiness_waits_total" || !ok {
				continue
			}
			for _, point := range sum.DataPoints {
				domain, _ := point.Attributes.Value("domain")
				value, _ := point.Attributes.Value("outcome")
				if domain.AsString() == string(reducercontract.DomainWorkloadCloudRelationshipMaterialization) && value.AsString() == outcome {
					total += point.Value
				}
			}
		}
	}
	return total
}
