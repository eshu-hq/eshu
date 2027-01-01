// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"github.com/eshu-hq/eshu/go/internal/facts"
	containerimage "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	kubernetescorrelation "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// handlerFactLoader serves the handler's scope-local loads from nothing and its
// cross-scope identity load from the real FactStore and identity cache, so the
// test drives the production path from the handler down to the epoch probe.
type handlerFactLoader struct {
	store *FactStore
}

func (handlerFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (l handlerFactLoader) ListActiveContainerImageIdentityFacts(ctx context.Context) ([]facts.Envelope, error) {
	return l.store.ListActiveContainerImageIdentityFacts(ctx)
}

// countingIdentityWriter records whether the handler reached its decision write.
type countingIdentityWriter struct {
	writes int
}

func (*countingIdentityWriter) ContainerImageIdentityActivationEpoch(context.Context, string, string) (int64, error) {
	return 1, nil
}

func (w *countingIdentityWriter) WriteContainerImageIdentityDecisions(
	context.Context,
	containerimage.ContainerImageIdentityWrite,
) (containerimage.ContainerImageIdentityWriteResult, error) {
	w.writes++
	return containerimage.ContainerImageIdentityWriteResult{}, nil
}

// TestContainerImageIdentityHandlerDecidesNothingOnATornSet drives the real
// handler over the real cache with an epoch flip injected on EVERY load attempt
// (#7805). The leader's own item must fail with a retryable error of class
// identity_epoch_unstable and must not reach its decision write: no item is
// decided on a set whose post-load probe differs from its pre-load probe.
func TestContainerImageIdentityHandlerDecidesNothingOnATornSet(t *testing.T) {
	t.Parallel()

	q := newFlightQueryer(1)
	secondGate := make(chan struct{})
	q.loadGates = map[int64]chan struct{}{2: secondGate}
	store := newFactStoreWithCache(q, 0)
	writer := &countingIdentityWriter{}
	handler := containerimage.ContainerImageIdentityHandler{
		FactLoader: handlerFactLoader{store: store},
		Writer:     writer,
	}

	type outcome struct {
		result reducercontract.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-unstable",
			ScopeID:      "scope-1",
			GenerationID: "gen-1",
			SourceSystem: "git",
			Domain:       reducercontract.DomainContainerImageIdentity,
			Cause:        "container image references observed",
		})
		done <- outcome{result: result, err: err}
	}()

	awaitLoadStarted(t, q)
	q.epoch.Store(2) // flip during attempt 1
	close(q.gate)
	awaitLoadStarted(t, q)
	q.epoch.Store(3) // flip again during attempt 2
	close(secondGate)

	got := <-done
	if got.err == nil {
		t.Fatalf("Handle() error = nil, want a retryable identity_epoch_unstable error")
	}
	if !reducercontract.IsRetryable(got.err) {
		t.Fatalf("Handle() error %v is not retryable", got.err)
	}
	var classified interface{ FailureClass() string }
	if !errors.As(got.err, &classified) || classified.FailureClass() != liveness.IdentityEpochUnstableFailureClass {
		t.Fatalf("Handle() error %v lacks failure class %q", got.err, liveness.IdentityEpochUnstableFailureClass)
	}
	if writer.writes != 0 {
		t.Fatalf("decision writes = %d, want 0 (nothing is decided on a torn set)", writer.writes)
	}
	if got.result.Status == reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle() result status = %q, want not succeeded", got.result.Status)
	}
	if loads := q.loadCalls.Load(); loads != 2 {
		t.Fatalf("loader executions = %d, want 2 (two bounded attempts, no third)", loads)
	}
}

// churningIdentityQueryer models the production contention behind the
// kubernetes_correlation_materialization identity_epoch_unstable dead-letters
// (#12231): every epoch probe sees a different 7-arm identity epoch because
// git and cloud image-reference facts keep committing, while the OCI rows a
// RUNS_IMAGE decision consumes never change. Every cross-scope source page
// returns one OCI tag observation and records its text so the test can prove
// which filter ran; the scope-local kubernetes_live load returns no rows.
type churningIdentityQueryer struct {
	epoch      atomic.Int64
	probeCalls atomic.Int64
	pageCalls  atomic.Int64
	mu         sync.Mutex
	pageTexts  []string
}

func (*churningIdentityQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("churningIdentityQueryer: unexpected ExecContext call")
}

func (q *churningIdentityQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == activefacts.ProbeIdentityEpochQuery || query == activefacts.ProbeKubernetesCorrelationOCIEpochQuery {
		epoch := int64(1) // the OCI-only epoch never moves
		if strings.Contains(query, "content_entity") {
			q.probeCalls.Add(1)
			epoch = q.epoch.Add(1) // a git/cloud commit landed since the last 7-arm probe
		}
		return &queueFakeRows{rows: [][]any{{
			epoch,
			sql.NullTime{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
			"",
		}}}, nil
	}
	if !isIdentityLoadQuery(query) || !strings.Contains(query, "oci_registry") {
		// The handler's scope-local kubernetes_live kinds load: nothing live.
		return &queueFakeRows{}, nil
	}
	q.pageCalls.Add(1)
	q.mu.Lock()
	q.pageTexts = append(q.pageTexts, query)
	q.mu.Unlock()
	return &queueFakeRows{rows: [][]any{{
		"fact-oci-1", "scope-oci", "gen-oci",
		"oci_registry.image_tag_observation", "stable-key-1", "1.0.0",
		"oci_registry", int64(0), "reported", "oci_registry",
		"source-key-1", "uri://example", "rec-1",
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		false,
		[]byte(`{}`),
	}}}, nil
}

// kubernetesCorrelationStoreLoader serves the handler's scope-local loads
// from nothing and every cross-scope load from the real FactStore through
// method promotion, so the handler picks whichever cross-scope loader the
// production FactStore implements.
type kubernetesCorrelationStoreLoader struct {
	*FactStore
}

func (kubernetesCorrelationStoreLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

type recordingKubernetesCorrelationEdgeWriter struct {
	retracts int
	writes   int
}

func (w *recordingKubernetesCorrelationEdgeWriter) WriteKubernetesCorrelationEdges(context.Context, []map[string]any, string, string, string) error {
	w.writes++
	return nil
}

func (w *recordingKubernetesCorrelationEdgeWriter) RetractKubernetesCorrelationEdges(context.Context, []string, string, string) error {
	w.retracts++
	return nil
}

// TestKubernetesCorrelationMaterializationIgnoresNonOCIIdentityChurn is the
// #12231 regression: kubernetes_correlation_materialization consumes only the
// OCI tag, manifest, and index rows of the identity set, yet it read them
// through the shared 7-arm liveness.IdentityEpochCache. Under sustained git/cloud
// identity churn every attempt failed identity_epoch_unstable, a counting
// failure class, so the intent dead-lettered although no OCI evidence moved.
// The handler must read its OCI source rows on their own consistent snapshot,
// never probe the 7-arm epoch, and succeed.
func TestKubernetesCorrelationMaterializationIgnoresNonOCIIdentityChurn(t *testing.T) {
	t.Parallel()

	q := &churningIdentityQueryer{}
	store := newFactStoreWithCache(q, 0)
	writer := &recordingKubernetesCorrelationEdgeWriter{}
	handler := kubernetescorrelation.KubernetesCorrelationMaterializationHandler{
		FactLoader: kubernetesCorrelationStoreLoader{FactStore: store},
		EdgeWriter: writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-k8s-churn",
		ScopeID:      "cluster-scope-1",
		GenerationID: "gen-1",
		SourceSystem: "kubernetes_live",
		Domain:       reducercontract.DomainKubernetesCorrelationMaterialization,
		Cause:        "kubernetes live workloads observed",
	})
	if err != nil {
		var classified interface{ FailureClass() string }
		if errors.As(err, &classified) {
			t.Fatalf("Handle() error = %v (failure class %q), want success under non-OCI identity churn", err, classified.FailureClass())
		}
		t.Fatalf("Handle() error = %v, want success under non-OCI identity churn", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle() status = %q, want succeeded", result.Status)
	}
	if probes := q.probeCalls.Load(); probes != 0 {
		t.Fatalf("7-arm identity epoch probes = %d, want 0 (the OCI source read must not contend on the shared epoch)", probes)
	}
	if pages := q.pageCalls.Load(); pages != 1 {
		t.Fatalf("source page queries = %d, want 1", pages)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, text := range q.pageTexts {
		for _, nonOCI := range []string{"content_entity", "aws_image_reference", "dockerfile_stages"} {
			if strings.Contains(text, nonOCI) {
				t.Fatalf("source page query reads non-OCI identity arm %q:\n%s", nonOCI, text)
			}
		}
	}
	if writer.retracts != 1 {
		t.Fatalf("retracts = %d, want 1", writer.retracts)
	}
}
