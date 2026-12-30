// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	reducerregistry "github.com/eshu-hq/eshu/go/internal/reducer/registry"
)

func TestRuntimeExecuteSkipsStaleGeneration(t *testing.T) {
	t.Parallel()

	handler := &stubHandler{
		result: reducercontract.Result{
			IntentID:        "intent-1",
			Domain:          reducercontract.DomainWorkloadIdentity,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "wrote 3 canonical nodes",
			CanonicalWrites: 3,
		},
	}

	registry := reducerregistry.NewRegistry()
	if err := registry.Register(reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkloadIdentity,
		Summary: "test domain",
		Ownership: reducerregistry.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: testTruthContract("workload_identity"),
		Handler:       handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	rt, err := NewRuntime(registry)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}

	// Generation checker says this generation is stale.
	rt.GenerationCheck = func(_ context.Context, scopeID, generationID string) (bool, error) {
		if scopeID == "scope-123" && generationID == "old-gen" {
			return false, nil
		}
		return true, nil
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "old-gen",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "test",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-999"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := rt.execute(context.Background(), intent)
	if err != nil {
		t.Fatalf("execute() error = %v, want nil", err)
	}

	if result.Status != reducercontract.ResultStatusSuperseded {
		t.Fatalf("execute() result.Status = %q, want %q", result.Status, reducercontract.ResultStatusSuperseded)
	}
	if result.CanonicalWrites != 0 {
		t.Fatalf("execute() result.CanonicalWrites = %d, want 0", result.CanonicalWrites)
	}
	if handler.handleCalls != 0 {
		t.Fatalf("handler was called %d times, want 0 (stale intent should be skipped)", handler.handleCalls)
	}
}

func TestRuntimeExecuteProceedsForCurrentGeneration(t *testing.T) {
	t.Parallel()

	handler := &stubHandler{
		result: reducercontract.Result{
			IntentID:        "intent-1",
			Domain:          reducercontract.DomainWorkloadIdentity,
			Status:          reducercontract.ResultStatusSucceeded,
			EvidenceSummary: "wrote 3 canonical nodes",
			CanonicalWrites: 3,
		},
	}

	registry := reducerregistry.NewRegistry()
	if err := registry.Register(reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkloadIdentity,
		Summary: "test domain",
		Ownership: reducerregistry.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: testTruthContract("workload_identity"),
		Handler:       handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	rt, err := NewRuntime(registry)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}

	// Generation checker says this generation is current.
	rt.GenerationCheck = func(_ context.Context, _, _ string) (bool, error) {
		return true, nil
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "current-gen",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "test",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-999"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := rt.execute(context.Background(), intent)
	if err != nil {
		t.Fatalf("execute() error = %v, want nil", err)
	}

	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("execute() result.Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	if result.CanonicalWrites != 3 {
		t.Fatalf("execute() result.CanonicalWrites = %d, want 3", result.CanonicalWrites)
	}
	if handler.handleCalls != 1 {
		t.Fatalf("handler was called %d times, want 1", handler.handleCalls)
	}
}

func TestRuntimeExecuteProceedsWhenGenerationCheckNil(t *testing.T) {
	t.Parallel()

	handler := &stubHandler{
		result: reducercontract.Result{
			IntentID:        "intent-1",
			Domain:          reducercontract.DomainWorkloadIdentity,
			Status:          reducercontract.ResultStatusSucceeded,
			CanonicalWrites: 5,
		},
	}

	registry := reducerregistry.NewRegistry()
	if err := registry.Register(reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkloadIdentity,
		Summary: "test domain",
		Ownership: reducerregistry.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: testTruthContract("workload_identity"),
		Handler:       handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	rt, err := NewRuntime(registry)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	// GenerationCheck is nil (default) — guard disabled.

	intent := reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "any-gen",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "test",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-999"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	result, err := rt.execute(context.Background(), intent)
	if err != nil {
		t.Fatalf("execute() error = %v, want nil", err)
	}

	if handler.handleCalls != 1 {
		t.Fatalf("handler was called %d times, want 1 (nil checker should not block)", handler.handleCalls)
	}
	if result.CanonicalWrites != 5 {
		t.Fatalf("execute() result.CanonicalWrites = %d, want 5", result.CanonicalWrites)
	}
}

func TestRuntimeExecutePropagatesGenerationCheckError(t *testing.T) {
	t.Parallel()

	handler := &stubHandler{
		result: reducercontract.Result{Status: reducercontract.ResultStatusSucceeded},
	}

	registry := reducerregistry.NewRegistry()
	if err := registry.Register(reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkloadIdentity,
		Summary: "test domain",
		Ownership: reducerregistry.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: testTruthContract("workload_identity"),
		Handler:       handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	rt, err := NewRuntime(registry)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}

	checkErr := errors.New("postgres connection refused")
	rt.GenerationCheck = func(_ context.Context, _, _ string) (bool, error) {
		return false, checkErr
	}

	intent := reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "gen-1",
		SourceSystem:    "git",
		Domain:          reducercontract.DomainWorkloadIdentity,
		Cause:           "test",
		EntityKeys:      []string{"workload:eshu"},
		RelatedScopeIDs: []string{"scope-999"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 11, 0, 0, 0, time.UTC),
		Status:          reducercontract.IntentStatusPending,
	}

	_, err = rt.execute(context.Background(), intent)
	if err == nil {
		t.Fatal("execute() error = nil, want non-nil")
	}
	if !errors.Is(err, checkErr) {
		t.Fatalf("execute() error = %v, want wrapped %v", err, checkErr)
	}
	if handler.handleCalls != 0 {
		t.Fatalf("handler was called %d times, want 0 (error should prevent execution)", handler.handleCalls)
	}
}

// stubHandler is a minimal Handler for generation guard tests.
type stubHandler struct {
	handleCalls int
	result      reducercontract.Result
	err         error
}

func (h *stubHandler) Handle(_ context.Context, _ reducercontract.Intent) (reducercontract.Result, error) {
	h.handleCalls++
	return h.result, h.err
}

// TestRuntimeExecuteDefersNotYetActiveGeneration pins #6686 in the runtime:
// a freshness check that reports a newer, still-pending generation must not
// become a superseded result (which Service acks succeeded); it must return
// the retryable, self-classified error so WorkSink.Fail retries the intent.
func TestRuntimeExecuteDefersNotYetActiveGeneration(t *testing.T) {
	t.Parallel()

	handler := &stubHandler{result: reducercontract.Result{IntentID: "intent-1", Domain: reducercontract.DomainWorkloadIdentity, Status: reducercontract.ResultStatusSucceeded}}
	registry := reducerregistry.NewRegistry()
	if err := registry.Register(reducercontract.DomainDefinition{
		Domain:        reducercontract.DomainWorkloadIdentity,
		Summary:       "test domain",
		Ownership:     reducerregistry.OwnershipShape{CrossSource: true, CrossScope: true, CanonicalWrite: true},
		TruthContract: testTruthContract("workload_identity"),
		Handler:       handler,
	}); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	rt, err := NewRuntime(registry)
	if err != nil {
		t.Fatalf("NewRuntime() error = %v", err)
	}
	rt.GenerationCheck = func(_ context.Context, scopeID, generationID string) (bool, error) {
		return false, reducercontract.GenerationNotYetActiveError{
			ScopeID: scopeID, GenerationID: generationID, ActiveGenerationID: "gen-1",
		}
	}

	result, err := rt.Execute(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-123",
		GenerationID: "gen-2",
		SourceSystem: "git",
		Domain:       reducercontract.DomainWorkloadIdentity,
		Cause:        "test",
		EntityKeys:   []string{"workload:eshu"},
		Status:       reducercontract.IntentStatusPending,
	})
	if err == nil {
		t.Fatalf("Execute() = %#v, nil error; want the not-yet-active deferral", result)
	}
	if result.Status == reducercontract.ResultStatusSuperseded {
		t.Fatal("Execute() returned a superseded result for a not-yet-active generation")
	}
	if !reducercontract.IsRetryable(err) || !errors.Is(err, reducercontract.ErrGenerationNotYetActive) {
		t.Fatalf("Execute() error = %v, want a retryable ErrGenerationNotYetActive", err)
	}
	var classed interface{ FailureClass() string }
	if !errors.As(err, &classed) || classed.FailureClass() != reducercontract.GenerationActivationNotReadyFailureClass {
		t.Fatalf("Execute() error = %v, want failure class %q", err, reducercontract.GenerationActivationNotReadyFailureClass)
	}
	if handler.handleCalls != 0 {
		t.Fatalf("handler calls = %d, want 0 while the generation is not active", handler.handleCalls)
	}
}
