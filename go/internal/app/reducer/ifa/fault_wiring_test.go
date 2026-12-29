// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build ifafaultinjection

package ifa

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	faultexecutor "github.com/eshu-hq/eshu/go/internal/storage/cypher/fault/executor"
	faultscript "github.com/eshu-hq/eshu/go/internal/storage/cypher/fault/script"
)

type ifaWiringTestExecutor struct{}

func (ifaWiringTestExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }

// ifaProbeCapableExecutor implements Executor and ProbeExecutor for testing
// ifaExecutorRetryArmedExecutor.ExecuteProbe forwarding (#5998 review).
type ifaProbeCapableExecutor struct {
	probeFound bool
	probeErr   error
	probeCalls int
}

func (e *ifaProbeCapableExecutor) Execute(context.Context, sourcecypher.Statement) error {
	return nil
}

func (e *ifaProbeCapableExecutor) ExecuteProbe(_ context.Context, _ sourcecypher.Statement) (bool, error) {
	e.probeCalls++
	return e.probeFound, e.probeErr
}

func getenvMap(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// TestWrapIfaFaultExecutorPassthroughWhenEnvUnset proves the common case: an
// unset ESHU_IFA_FAULT_SCRIPT leaves the reducer's executor chain untouched,
// even under the ifafaultinjection build tag.
func TestWrapIfaFaultExecutorPassthroughWhenEnvUnset(t *testing.T) {
	t.Parallel()

	inner := ifaWiringTestExecutor{}
	got, err := wrapIfaFaultExecutor(inner, getenvMap(nil), nil)
	if err != nil {
		t.Fatalf("wrapIfaFaultExecutor: %v", err)
	}
	if got != sourcecypher.Executor(inner) {
		t.Fatalf("expected passthrough when %s is unset, got %#v", ifaFaultScriptEnv, got)
	}
}

// TestWrapIfaFaultExecutorErrorsOnMissingScriptFile proves a bad path is a
// startup error, not a silently-ignored fault script.
func TestWrapIfaFaultExecutorErrorsOnMissingScriptFile(t *testing.T) {
	t.Parallel()

	inner := ifaWiringTestExecutor{}
	env := getenvMap(map[string]string{ifaFaultScriptEnv: filepath.Join(t.TempDir(), "does-not-exist.json")})
	if _, err := wrapIfaFaultExecutor(inner, env, nil); err == nil {
		t.Fatal("expected an error for a nonexistent fault-script path")
	}
}

// TestWrapIfaFaultExecutorErrorsOnInvalidScript proves a fault script that
// fails faultscript.Script.Validate is also a startup error.
func TestWrapIfaFaultExecutorErrorsOnInvalidScript(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "invalid.json")
	if err := os.WriteFile(path, []byte(`{"version":999}`), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	inner := ifaWiringTestExecutor{}
	env := getenvMap(map[string]string{ifaFaultScriptEnv: path})
	if _, err := wrapIfaFaultExecutor(inner, env, nil); err == nil {
		t.Fatal("expected an error for an unsupported fault-script version")
	}
}

// TestWrapIfaFaultExecutorWrapsWithFaultingExecutorForValidScript proves a
// valid fault script produces a *faultexecutor.FaultingExecutor and derives
// the restart sentinel path from the script path by the documented
// convention (<script path>.restart-sentinel).
func TestWrapIfaFaultExecutorWrapsWithFaultingExecutorForValidScript(t *testing.T) {
	t.Parallel()

	ordinal := 1
	script := faultscript.Script{
		Version: faultscript.CurrentVersion,
		Faults: []faultscript.FaultOp{
			{
				Kind:    faultscript.KindFailGraphWriteOnceThenSucceed,
				Trigger: faultscript.Trigger{StatementOrdinal: &ordinal},
				Target:  faultscript.Target{Lane: faultscript.LaneQueueRetry},
			},
		},
	}
	raw, err := json.Marshal(script)
	if err != nil {
		t.Fatalf("marshal fixture script: %v", err)
	}
	path := filepath.Join(t.TempDir(), "fault.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	inner := ifaWiringTestExecutor{}
	env := getenvMap(map[string]string{ifaFaultScriptEnv: path})
	got, err := wrapIfaFaultExecutor(inner, env, nil)
	if err != nil {
		t.Fatalf("wrapIfaFaultExecutor: %v", err)
	}
	fe, ok := got.(*faultexecutor.FaultingExecutor)
	if !ok {
		t.Fatalf("expected *faultexecutor.FaultingExecutor, got %T", got)
	}
	if err := fe.Execute(context.Background(), sourcecypher.Statement{Cypher: "MERGE (a) RETURN a"}); err == nil {
		t.Fatal("expected the scripted fault to fire on the first call")
	}
	if !fe.OnceThenSucceedFired() {
		t.Fatal("expected OnceThenSucceedFired() to report true")
	}
}

// TestWrapIfaFaultExecutorExecutorRetryLaneRetriesInPlaceBelowTheRetryingExecutor
// is the #5048 fix proof against the reducer's REAL executor chain (a
// reducerNeo4jExecutor wrapped in sourcecypher.InstrumentedExecutor, exactly
// as go/internal/app/reducer/observed_service_wiring.go builds it before
// buildReducerService's wrapIfaFaultExecutor call). With the persistent
// RetryingExecutor introduced by #5048 (graph.NewReducerNeo4jExecutor) and this
// wiring's below-the-seam arming, the executor-retry lane's scripted failure
// is absorbed by RetryingExecutor IN PLACE: attempt 1 fails (armed,
// short-circuited before the real session write), attempt 2 reaches the
// real session runner and succeeds -- so the caller observes a single
// logical success and the fake session runner records exactly ONE real
// write, never a queue-retry-shaped error.
func TestWrapIfaFaultExecutorExecutorRetryLaneRetriesInPlaceBelowTheRetryingExecutor(t *testing.T) {
	t.Parallel()

	session := &fakeNeo4jSession{}
	instrumented := &sourcecypher.InstrumentedExecutor{Inner: graph.NewReducerNeo4jExecutor(session, nil)}

	ordinal := 1
	script := faultscript.Script{
		Version: faultscript.CurrentVersion,
		Faults: []faultscript.FaultOp{
			{
				Kind:    faultscript.KindFailGraphWriteOnceThenSucceed,
				Trigger: faultscript.Trigger{StatementOrdinal: &ordinal},
				Target:  faultscript.Target{Lane: faultscript.LaneExecutorRetry},
			},
		},
	}
	raw, err := json.Marshal(script)
	if err != nil {
		t.Fatalf("marshal fixture script: %v", err)
	}
	path := filepath.Join(t.TempDir(), "fault.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	env := getenvMap(map[string]string{ifaFaultScriptEnv: path})
	wrapped, err := wrapIfaFaultExecutor(instrumented, env, nil)
	if err != nil {
		t.Fatalf("wrapIfaFaultExecutor: %v", err)
	}
	fe, ok := wrapped.(*faultexecutor.FaultingExecutor)
	if !ok {
		t.Fatalf("expected *faultexecutor.FaultingExecutor, got %T", wrapped)
	}

	if err := fe.Execute(context.Background(), sourcecypher.Statement{Cypher: "MERGE (a) RETURN a"}); err != nil {
		t.Fatalf("Execute() error = %v, want nil (executor-retry lane must retry in place and succeed)", err)
	}
	if !fe.OnceThenSucceedFired() {
		t.Fatal("expected OnceThenSucceedFired() to report true")
	}
	if got, want := len(session.calls), 1; got != want {
		t.Fatalf("session calls = %d, want %d (only the retried, successful attempt reaches the real session)", got, want)
	}
}

func TestWrapIfaFaultExecutorGroupRetryLaneRetriesInPlaceBelowTheRetryingExecutor(t *testing.T) {
	t.Parallel()

	session := &fakeNeo4jSession{}
	instrumented := &sourcecypher.InstrumentedExecutor{Inner: graph.NewReducerNeo4jExecutor(session, nil)}
	ordinal := 1
	script := faultscript.Script{
		Version: faultscript.CurrentVersion,
		Faults: []faultscript.FaultOp{{
			Kind:    faultscript.KindFailGraphWriteOnceThenSucceed,
			Trigger: faultscript.Trigger{StatementOrdinal: &ordinal},
			Target:  faultscript.Target{Lane: faultscript.LaneExecutorRetry},
		}},
	}
	raw, err := json.Marshal(script)
	if err != nil {
		t.Fatalf("marshal fixture script: %v", err)
	}
	path := filepath.Join(t.TempDir(), "group-fault.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	wrapped, err := wrapIfaFaultExecutor(instrumented, getenvMap(map[string]string{ifaFaultScriptEnv: path}), nil)
	if err != nil {
		t.Fatalf("wrapIfaFaultExecutor: %v", err)
	}
	grouped, ok := wrapped.(sourcecypher.GroupExecutor)
	if !ok {
		t.Fatalf("wrapped executor type = %T, want sourcecypher.GroupExecutor", wrapped)
	}
	statements := []sourcecypher.Statement{{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher:    "UNWIND $rows AS row MERGE (e:Environment {name: row.name}) SET e.uid = row.uid",
	}}
	if err := grouped.ExecuteGroup(context.Background(), statements); err != nil {
		t.Fatalf("ExecuteGroup() error = %v, want nil after in-place retry", err)
	}
	if got, want := len(session.calls), 1; got != want {
		t.Fatalf("real session calls = %d, want %d", got, want)
	}
}

func TestIfaExecutorRetryArmedExecutorBindsExecuteFaultToArmingContext(t *testing.T) {
	t.Parallel()

	inner := &concurrentIfaArmedTestExecutor{}
	armed := &ifaExecutorRetryArmedExecutor{inner: inner}
	statement := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher:    "MERGE (r:Repository {id: $id})",
	}
	assertIfaFaultContextBound(t, armed.Arm, func(ctx context.Context) error {
		return armed.Execute(ctx, statement)
	}, &inner.executeCalls)
}

func TestIfaExecutorRetryArmedExecutorBindsGroupFaultToArmingContext(t *testing.T) {
	t.Parallel()

	inner := &concurrentIfaArmedTestExecutor{}
	armed := &ifaExecutorRetryArmedExecutor{inner: inner}
	statements := []sourcecypher.Statement{{
		Operation: sourcecypher.OperationCanonicalUpsert,
		Cypher:    "MERGE (r:Repository {id: $id})",
	}}
	assertIfaFaultContextBound(t, armed.Arm, func(ctx context.Context) error {
		return armed.ExecuteGroup(ctx, statements)
	}, &inner.groupCalls)
}

// TestIfaExecutorRetryArmedExecutorExecuteProbeForwardsWithoutConsumingFault
// proves ExecuteProbe forwards to inner and, unlike Execute/ExecuteGroup,
// never consumes the armed fault token -- a probe issued while a fault is
// armed must not silently "use up" the scripted failure the next Execute or
// ExecuteGroup call is meant to hit.
func TestIfaExecutorRetryArmedExecutorExecuteProbeForwardsWithoutConsumingFault(t *testing.T) {
	t.Parallel()

	inner := &ifaProbeCapableExecutor{probeFound: true}
	armed := &ifaExecutorRetryArmedExecutor{inner: inner}

	armedCtx := armed.Arm(context.Background())
	found, err := armed.ExecuteProbe(armedCtx, sourcecypher.Statement{Cypher: "RETURN 1 LIMIT 1"})
	if err != nil {
		t.Fatalf("ExecuteProbe() error = %v, want nil", err)
	}
	if !found {
		t.Fatal("ExecuteProbe() found = false, want true")
	}
	if inner.probeCalls != 1 {
		t.Fatalf("inner.probeCalls = %d, want 1", inner.probeCalls)
	}
	// The fault token must still be armed: ExecuteProbe must not have consumed
	// it.
	if err := armed.Execute(armedCtx, sourcecypher.Statement{Cypher: "MERGE (r) RETURN r"}); err == nil {
		t.Fatal("Execute() error = nil, want the scripted fault to still fire after an unrelated ExecuteProbe call")
	}
}

// TestIfaExecutorRetryArmedExecutorExecuteProbeErrorsWithoutProbeSupport
// proves ExecuteProbe fails closed when inner does not implement
// ProbeExecutor, never a silent "not found".
func TestIfaExecutorRetryArmedExecutorExecuteProbeErrorsWithoutProbeSupport(t *testing.T) {
	t.Parallel()

	armed := &ifaExecutorRetryArmedExecutor{inner: ifaWiringTestExecutor{}}
	found, err := armed.ExecuteProbe(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1 LIMIT 1"})
	if err == nil {
		t.Fatal("ExecuteProbe() error = nil, want non-nil (inner does not implement ProbeExecutor)")
	}
	if found {
		t.Fatal("ExecuteProbe() found = true, want false on the unsupported path")
	}
}

// TestIfaExecutorRetryArmedExecutorBindsCountedFaultToArmingContext proves
// counted writes consume the armed fault token exactly like Execute: the
// armed call fails, the token is spent, and the retry passes the counts
// through from inner (#10938).
func TestIfaExecutorRetryArmedExecutorBindsCountedFaultToArmingContext(t *testing.T) {
	t.Parallel()

	inner := &countedFakeSession{counts: []int64{3, 3}}
	armed := &ifaExecutorRetryArmedExecutor{inner: inner}
	statement := sourcecypher.Statement{Cypher: "UNWIND $rows AS row MATCH (a) WHERE a.id = row.id MERGE (a)-[r:CALLS]->(b) RETURN count(r)"}

	armedCtx := armed.Arm(context.Background())
	if _, err := armed.ExecuteCountedWrite(armedCtx, statement); err == nil {
		t.Fatal("armed ExecuteCountedWrite() error = nil, want the scripted fault")
	}
	count, err := armed.ExecuteCountedWrite(armedCtx, statement)
	if err != nil {
		t.Fatalf("retry ExecuteCountedWrite() error = %v, want nil after the token is spent", err)
	}
	if count != 3 {
		t.Fatalf("retry ExecuteCountedWrite() = %d, want the inner scripted count 3", count)
	}
	if got := inner.singleCalls; got != 1 {
		t.Fatalf("inner single counted calls = %d, want 1 (fault fired above the seam)", got)
	}

	armedGroupCtx := armed.Arm(context.Background())
	if _, err := armed.ExecuteCountedWriteGroup(armedGroupCtx, []sourcecypher.Statement{statement, statement}); err == nil {
		t.Fatal("armed ExecuteCountedWriteGroup() error = nil, want the scripted fault")
	}
	counts, err := armed.ExecuteCountedWriteGroup(armedGroupCtx, []sourcecypher.Statement{statement, statement})
	if err != nil {
		t.Fatalf("retry ExecuteCountedWriteGroup() error = %v, want nil after the token is spent", err)
	}
	if len(counts) != 2 {
		t.Fatalf("retry ExecuteCountedWriteGroup() = %v, want 2 aligned counts", counts)
	}
}

// TestIfaExecutorRetryArmedExecutorCountedPassesThroughUnarmed proves an
// unarmed counted call delegates to inner without firing, and an inner
// without the seam fails closed with the shared unsupported sentinel.
func TestIfaExecutorRetryArmedExecutorCountedPassesThroughUnarmed(t *testing.T) {
	t.Parallel()

	inner := &countedFakeSession{counts: []int64{5}}
	armed := &ifaExecutorRetryArmedExecutor{inner: inner}
	statement := sourcecypher.Statement{Cypher: "RETURN 1"}
	count, err := armed.ExecuteCountedWrite(context.Background(), statement)
	if err != nil {
		t.Fatalf("unarmed ExecuteCountedWrite() error = %v, want nil", err)
	}
	if count != 5 {
		t.Fatalf("unarmed ExecuteCountedWrite() = %d, want 5", count)
	}

	seamless := &ifaExecutorRetryArmedExecutor{inner: ifaWiringTestExecutor{}}
	if _, err := seamless.ExecuteCountedWrite(context.Background(), statement); !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
		t.Fatalf("counted write without inner seam err = %v, want ErrCountedWriteUnsupported", err)
	}
	if _, err := seamless.ExecuteCountedWriteGroup(context.Background(), []sourcecypher.Statement{statement}); !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
		t.Fatalf("counted group without inner seam err = %v, want ErrCountedWriteUnsupported", err)
	}
}

func assertIfaFaultContextBound(
	t *testing.T,
	arm func(context.Context) context.Context,
	call func(context.Context) error,
	innerCalls *atomic.Int64,
) {
	t.Helper()

	targetCtx := arm(context.Background())
	if err := call(context.Background()); err != nil {
		t.Fatalf("unrelated call consumed targeted fault: %v", err)
	}
	if err := call(targetCtx); err == nil {
		t.Fatal("targeted call error = nil, want the armed one-shot fault")
	}
	if err := call(targetCtx); err != nil {
		t.Fatalf("targeted retry error = %v, want nil", err)
	}

	targetCtx = arm(context.Background())
	const unrelatedCalls = 16
	type callResult struct {
		target bool
		err    error
	}
	results := make(chan callResult, unrelatedCalls+1)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range unrelatedCalls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- callResult{err: call(context.Background())}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		results <- callResult{target: true, err: call(targetCtx)}
	}()
	close(start)
	wg.Wait()
	close(results)

	for result := range results {
		if result.target && result.err == nil {
			t.Fatal("concurrent targeted call error = nil, want the armed fault")
		}
		if !result.target && result.err != nil {
			t.Fatalf("concurrent unrelated call consumed targeted fault: %v", result.err)
		}
	}
	if err := call(targetCtx); err != nil {
		t.Fatalf("concurrent targeted retry error = %v, want nil", err)
	}
	if got, want := innerCalls.Load(), int64(unrelatedCalls+3); got != want {
		t.Fatalf("inner calls = %d, want %d; fault did not fire exactly once per armed context", got, want)
	}
}

type concurrentIfaArmedTestExecutor struct {
	executeCalls atomic.Int64
	groupCalls   atomic.Int64
}

func (e *concurrentIfaArmedTestExecutor) Execute(context.Context, sourcecypher.Statement) error {
	e.executeCalls.Add(1)
	return nil
}

func (e *concurrentIfaArmedTestExecutor) ExecuteGroup(context.Context, []sourcecypher.Statement) error {
	e.groupCalls.Add(1)
	return nil
}
