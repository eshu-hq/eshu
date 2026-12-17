// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercloudinventory "github.com/eshu-hq/eshu/go/internal/reducer/cloudinventory"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

// nornicDBRepositoryCommitUniqueConflictMessage is the exact NornicDB
// commit-time UNIQUE conflict body observed in the #7304 CI failure of
// TestLiveRepositoryFirstCreationMergeRaceKeepsOneNode (live-backend job,
// NornicDB leg): 50 concurrent first-creation MERGEs of one Repository id can
// fail one loser's commit with this shape instead of converging in place.
const nornicDBRepositoryCommitUniqueConflictMessage = "commit failed: constraint violation: " +
	"Constraint violation (UNIQUE on Repository.[id]): " +
	"Node with id=repository:wd7285-000-race-1 already exists (uid=0)."

// alwaysFailsWithGroupError is a GroupExecutor stub that returns the same
// error on every call, so a test can prove classification (does the
// production retry chain ever give up and hand back a Retryable error) without
// needing convergence.
type alwaysFailsWithGroupError struct {
	calls atomic.Int32
	err   error
}

func (e *alwaysFailsWithGroupError) Execute(context.Context, cypher.Statement) error {
	e.calls.Add(1)
	return e.err
}

func (e *alwaysFailsWithGroupError) ExecuteGroup(context.Context, []cypher.Statement) error {
	e.calls.Add(1)
	return e.err
}

// TestRepositoryFirstCreationMergeRaceErrorIsClassifiedRetryable is a hermetic
// (non-live) unit proof for the retry contract
// TestLiveRepositoryFirstCreationMergeRaceKeepsOneNode now depends on: the
// exact NornicDB commit-time UNIQUE conflict error string captured from the
// #7304 CI failure must be classified retryable by the same production chain
// that test wraps its writes in -- the persistent *cypher.RetryingExecutor
// every canonical/reducer writer runs through, followed by
// failure.IsRetryable, the projector's live retry-decision authority
// (internal/projector/failure/dead_letter_triage.go). Without this, the live
// test's classification check would either always fail closed (masking the
// real regression class) or silently stop verifying anything.
func TestRepositoryFirstCreationMergeRaceErrorIsClassifiedRetryable(t *testing.T) {
	conflictErr := &neo4jdriver.Neo4jError{
		Code: "Neo.ClientError.Transaction.TransactionCommitFailed",
		Msg:  nornicDBRepositoryCommitUniqueConflictMessage,
	}
	inner := &alwaysFailsWithGroupError{err: conflictErr}
	retrying := &cypher.RetryingExecutor{Inner: inner, MaxRetries: 2, BaseDelay: time.Millisecond}

	err := retrying.ExecuteGroup(context.Background(), []cypher.Statement{{
		Cypher: cypher.CanonicalRepoDependencyUpsertCypher,
	}})

	if err == nil {
		t.Fatal("ExecuteGroup = nil, want the stub's persistent conflict error (it never succeeds)")
	}
	if got := inner.calls.Load(); got != 3 { // initial attempt + 2 configured retries
		t.Fatalf("inner ExecuteGroup calls = %d, want 3 (RetryingExecutor did not replay the MERGE in-process)", got)
	}
	if !failure.IsRetryable(err) {
		t.Fatalf("failure.IsRetryable(%v) = false, want true: the exact #7304 NornicDB commit-time UNIQUE "+
			"conflict message must be classified retryable so the projector requeues instead of dead-lettering", err)
	}
}

type driftMismatchStubRows struct {
	active string
	read   bool
}

func (r *driftMismatchStubRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *driftMismatchStubRows) Scan(dest ...any) error {
	target, ok := dest[0].(*sql.NullString)
	if !ok {
		return fmt.Errorf("unexpected scan target %T", dest[0])
	}
	*target = sql.NullString{String: r.active, Valid: true}
	return nil
}

func (*driftMismatchStubRows) Err() error   { return nil }
func (*driftMismatchStubRows) Close() error { return nil }

type driftMismatchStubDB struct{ active string }

func (d driftMismatchStubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return &driftMismatchStubRows{active: d.active}, nil
}

func (driftMismatchStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected write")
}

func (d driftMismatchStubDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return driftMismatchStubTx{driftMismatchStubDB: d}, nil
}

type driftMismatchStubTx struct{ driftMismatchStubDB }

func (driftMismatchStubTx) Commit() error   { return nil }
func (driftMismatchStubTx) Rollback() error { return nil }

type driftMismatchInventoryLoader struct {
	overlay postgres.TerraformDriftOverlay
	scopeID string
	anchor  string
}

func (l driftMismatchInventoryLoader) LoadCloudInventoryEvidence(
	ctx context.Context,
	_, _ string,
) ([]reducercloudinventory.CloudInventoryRecord, error) {
	_, err := l.overlay.LoadDriftConfig(ctx, l.scopeID, l.anchor)
	return nil, err
}

type driftMismatchNoopWriter struct{}

func (driftMismatchNoopWriter) WriteCloudInventoryAdmission(
	context.Context,
	reducercloudinventory.CloudInventoryAdmissionWrite,
) (reducercloudinventory.CloudInventoryAdmissionWriteResult, error) {
	return reducercloudinventory.CloudInventoryAdmissionWriteResult{}, nil
}

type driftMismatchSingleSource struct {
	intent *reducercontract.Intent
}

func (s *driftMismatchSingleSource) Claim(context.Context) (reducercontract.Intent, bool, error) {
	if s.intent == nil {
		return reducercontract.Intent{}, false, nil
	}
	out := *s.intent
	s.intent = nil
	return out, true, nil
}

type driftMismatchRecordingSink struct {
	failedCause error
}

func (*driftMismatchRecordingSink) Ack(context.Context, reducercontract.Intent, reducercontract.Result) error {
	return nil
}

func (s *driftMismatchRecordingSink) Fail(_ context.Context, _ reducercontract.Intent, cause error) error {
	s.failedCause = cause
	return nil
}

type driftMismatchFuncExecutor func(context.Context, reducercontract.Intent) (reducercontract.Result, error)

func (fn driftMismatchFuncExecutor) Execute(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	return fn(ctx, intent)
}

// TestDriftOverlayGenerationMismatchClassifiedRetryableByReducer is the #12942
// end-to-end classification proof: a LoadDriftConfig stale-anchor error wrapped
// by a real reducer handler (CloudInventoryAdmissionHandler) must be classified
// retryable under terraform_drift_overlay_generation_mismatch by the reducer
// service, retry authority, and queue triage — never projection_bug.
func TestDriftOverlayGenerationMismatchClassifiedRetryableByReducer(t *testing.T) {
	t.Parallel()

	const (
		configScope = "repository:infra"
		staleAnchor = "gen-anchor-old"
		activeGen   = "gen-active-new"
	)
	overlay := postgres.TerraformDriftOverlay{
		Store: postgres.NewFactStore(driftMismatchStubDB{active: activeGen}),
	}
	handler := reducercloudinventory.CloudInventoryAdmissionHandler{
		EvidenceLoader: driftMismatchInventoryLoader{
			overlay: overlay,
			scopeID: configScope,
			anchor:  staleAnchor,
		},
		Writer: driftMismatchNoopWriter{},
	}

	intent := reducercontract.Intent{
		IntentID:     "intent-cloud-inv-12942",
		ScopeID:      "aws:111122223333:us-east-1",
		GenerationID: "gen-aws-1",
		Domain:       reducercontract.DomainCloudInventoryAdmission,
		AttemptCount: 1,
		AvailableAt:  time.Now().UTC(),
	}
	source := &driftMismatchSingleSource{intent: &intent}
	sink := &driftMismatchRecordingSink{}
	var logs bytes.Buffer
	service := reducer.Service{
		PollInterval: time.Millisecond,
		WorkSource:   source,
		Executor:     driftMismatchFuncExecutor(handler.Handle),
		WorkSink:     sink,
		Wait:         func(context.Context, time.Duration) error { return context.Canceled },
		Logger:       slog.New(slog.NewJSONHandler(&logs, nil)),
	}

	if err := service.Run(context.Background()); err != nil {
		t.Fatalf("Service.Run() error = %v, want nil", err)
	}
	if sink.failedCause == nil {
		t.Fatal("WorkSink.Fail() cause = nil, want wrapped DriftConfigGenerationMismatchError")
	}

	var mismatch *postgres.DriftConfigGenerationMismatchError
	if !errors.As(sink.failedCause, &mismatch) {
		t.Fatalf("WorkSink.Fail() cause %v does not unwrap to *postgres.DriftConfigGenerationMismatchError", sink.failedCause)
	}
	if !reducer.IsRetryable(sink.failedCause) {
		t.Fatalf("reducer.IsRetryable(%v) = false, want true", sink.failedCause)
	}
	retryClass, _, _ := queuestore.QueueFailureMetadata(sink.failedCause, "reducer_failed")
	if retryClass != postgres.TerraformDriftOverlayGenerationMismatchFailureClass {
		t.Fatalf("QueueFailureMetadata() class = %q, want %q", retryClass, postgres.TerraformDriftOverlayGenerationMismatchFailureClass)
	}
	dlClass, _, _ := queuestore.DeadLetterTriageMetadata(sink.failedCause, "reduce_intent", reducer.IsRetryable(sink.failedCause))
	if dlClass != postgres.TerraformDriftOverlayGenerationMismatchFailureClass {
		t.Fatalf("DeadLetterTriageMetadata() class = %q, want %q (never projection_bug)", dlClass, postgres.TerraformDriftOverlayGenerationMismatchFailureClass)
	}
	logOutput := logs.String()
	wantClassJSON := `"failure_class":"` + postgres.TerraformDriftOverlayGenerationMismatchFailureClass + `"`
	if !strings.Contains(logOutput, wantClassJSON) {
		t.Fatalf("reducer service log missing %s: %s", wantClassJSON, logOutput)
	}
	if strings.Contains(logOutput, `"failure_class":"projection_bug"`) {
		t.Fatalf("reducer service log misclassified mismatch as projection_bug: %s", logOutput)
	}
}
