// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func newTestRuntimeForCoverage(t *testing.T, handler Handler) *Runtime {
	t.Helper()
	reg := NewRegistry()
	if err := reg.Register(DomainDefinition{
		Domain:  DomainWorkloadIdentity,
		Summary: "test workload identity",
		Ownership: OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "workload_identity",
			SourceLayers:  []truth.Layer{truth.LayerSourceDeclaration},
		},
		Handler: handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	rt, err := NewRuntime(reg)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	return rt
}

func validTestIntent(id string, now time.Time) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID:        id,
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          DomainWorkloadIdentity,
		Cause:           "unit test",
		EntityKeys:      []string{"workload:api"},
		RelatedScopeIDs: []string{"scope-1"},
		EnqueuedAt:      now,
		AvailableAt:     now,
		Status:          IntentStatusPending,
	}
}

func TestRuntimeEnqueueAndRunOnceValidationAndFailurePaths(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.May, 1, 12, 0, 0, 0, time.UTC)

	t.Run("enqueue validation", func(t *testing.T) {
		t.Parallel()
		rt := newTestRuntimeForCoverage(t, HandlerFunc(func(context.Context, reducercontract.Intent) (reducercontract.Result, error) {
			return reducercontract.Result{Status: ResultStatusSucceeded}, nil
		}))
		if _, err := rt.Enqueue(time.Time{}, validTestIntent("i-zero", now)); err == nil {
			t.Fatal("Enqueue(zero now) error = nil, want error")
		}
		if _, err := rt.Enqueue(now, reducercontract.Intent{}); err == nil {
			t.Fatal("Enqueue(invalid intent) error = nil, want error")
		}
		unreg := validTestIntent("i-unreg", now)
		unreg.Domain = DomainCloudAssetResolution
		if _, err := rt.Enqueue(now, unreg); err == nil {
			t.Fatal("Enqueue(unregistered domain) error = nil, want error")
		}
		nonPending := validTestIntent("i-claimed", now)
		nonPending.Status = IntentStatusClaimed
		if _, err := rt.Enqueue(now, nonPending); err == nil {
			t.Fatal("Enqueue(non-pending status) error = nil, want error")
		}
	})

	t.Run("runonce validation and handler failure modes", func(t *testing.T) {
		t.Parallel()
		call := 0
		rt := newTestRuntimeForCoverage(t, HandlerFunc(func(_ context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
			call++
			switch call {
			case 1:
				return reducercontract.Result{}, errors.New("handler boom")
			case 2:
				return reducercontract.Result{
					IntentID:        intent.IntentID,
					Domain:          intent.Domain,
					Status:          reducercontract.ResultStatusFailed,
					EvidenceSummary: "explicit fail",
				}, nil
			default:
				return reducercontract.Result{}, nil
			}
		}))

		if _, err := rt.RunOnce(context.Background(), time.Time{}, 1); err == nil {
			t.Fatal("RunOnce(zero now) error = nil, want error")
		}
		if _, err := rt.RunOnce(context.Background(), now, 0); err == nil {
			t.Fatal("RunOnce(max=0) error = nil, want error")
		}
		empty, err := rt.RunOnce(context.Background(), now, 5)
		if err != nil || empty.Claimed != 0 {
			t.Fatalf("RunOnce(empty) = (%+v, %v), want 0 claimed and nil error", empty, err)
		}

		for _, id := range []string{"i-err", "i-fail-status", "i-ok"} {
			if _, err := rt.Enqueue(now, validTestIntent(id, now)); err != nil {
				t.Fatalf("Enqueue(%s) error = %v", id, err)
			}
		}
		report, err := rt.RunOnce(context.Background(), now, 3)
		if err != nil {
			t.Fatalf("RunOnce() error = %v", err)
		}
		if report.Claimed != 3 || report.Processed != 3 || report.Failed != 2 || report.Succeeded != 1 {
			t.Fatalf("RunOnce() report = %+v, want claimed=3 processed=3 failed=2 succeeded=1", report)
		}

		// Canceled context marks claimed intent failed.
		if _, err := rt.Enqueue(now, validTestIntent("i-cancel", now)); err != nil {
			t.Fatalf("Enqueue(i-cancel) error = %v", err)
		}
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		cancelReport, err := rt.RunOnce(canceledCtx, now, 1)
		if err != nil {
			t.Fatalf("RunOnce(canceled) error = %v", err)
		}
		if cancelReport.Failed != 1 || cancelReport.Succeeded != 0 {
			t.Fatalf("RunOnce(canceled) report = %+v, want failed=1 succeeded=0", cancelReport)
		}

		// Pending intent plus historical states reflected in Stats().
		if _, err := rt.Enqueue(now, validTestIntent("i-pending", now.Add(time.Minute))); err != nil {
			t.Fatalf("Enqueue(i-pending) error = %v", err)
		}
		stats := rt.Stats()
		if stats.Pending != 1 || stats.Succeeded != 1 || stats.Failed != 3 || len(stats.Domains) != 1 {
			t.Fatalf("Stats() = %+v, want pending=1 succeeded=1 failed=3 domains=1", stats)
		}
	})
}

func TestDirectMaterializedEdgeFamilyExports(t *testing.T) {
	t.Parallel()

	if got := SharedProjectionEdgeWritePort(); got != "WriteEdges" {
		t.Fatalf("SharedProjectionEdgeWritePort() = %q, want WriteEdges", got)
	}
	families := DirectMaterializedEdgeFamilies()
	if len(families) == 0 {
		t.Fatal("DirectMaterializedEdgeFamilies() returned empty slice")
	}
	ports := DirectMaterializedEdgeWritePorts()
	if len(ports) == 0 {
		t.Fatal("DirectMaterializedEdgeWritePorts() returned empty slice")
	}
	for _, port := range ports {
		family, ok := DirectMaterializedEdgeFamilyForPort(port)
		if !ok || family == "" {
			t.Fatalf("DirectMaterializedEdgeFamilyForPort(%q) = (%q, %v), want non-empty true", port, family, ok)
		}
	}
	if _, ok := DirectMaterializedEdgeFamilyForPort("UnclassifiedPort"); ok {
		t.Fatal("DirectMaterializedEdgeFamilyForPort(UnclassifiedPort) = true, want false")
	}
	if nodeOnly := DirectMaterializedEdgeNodeOnlyWritePorts(); len(nodeOnly) == 0 {
		t.Fatal("DirectMaterializedEdgeNodeOnlyWritePorts() returned empty slice")
	}
}
