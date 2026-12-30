// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// stubCodeImportFactLoader serves the scope-local file facts and the cross-scope
// package-ownership facts the code-import handler needs.
type stubCodeImportFactLoader struct {
	fileFacts      []facts.Envelope
	ownershipFacts []facts.Envelope
}

func (s *stubCodeImportFactLoader) ListFacts(
	_ context.Context,
	_ string,
	_ string,
) ([]facts.Envelope, error) {
	return s.fileFacts, nil
}

func (s *stubCodeImportFactLoader) ListActivePackageOwnershipFacts(
	_ context.Context,
) ([]facts.Envelope, error) {
	return s.ownershipFacts, nil
}

// codeImportOwnershipCorrelationFact builds a persisted ownership correlation
// fact carrying the package_id, owner repository_id, and outcome the decoder
// reads.
func codeImportOwnershipCorrelationFact(packageID, repositoryID, outcome string, observedAt time.Time) facts.Envelope {
	return facts.Envelope{
		FactID:        "ownership:" + packageID,
		FactKind:      correlation.PackageOwnershipFactKind,
		ObservedAt:    observedAt,
		StableFactKey: "ownership:" + packageID,
		Payload: map[string]any{
			"package_id":    packageID,
			"repository_id": repositoryID,
			"outcome":       outcome,
		},
	}
}

// TestCodeImportRepoEdgeHandlerProjectsEdgeForExternalImport proves the handler
// resolves a per-file external import to its owning repository through the
// cross-scope ownership facts and enqueues one DEPENDS_ON upsert intent on the
// shared repo-dependency lane with evidence_source = projection/code-imports.
func TestCodeImportRepoEdgeHandlerProjectsEdgeForExternalImport(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	packageID := "npm://registry.npmjs.org/express"
	loader := &stubCodeImportFactLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express", "./local"}),
		},
		ownershipFacts: []facts.Envelope{
			packageRegistryPackageFact(packageID, "npm", "express", "", observedAt),
			codeImportOwnershipCorrelationFact(packageID, "owner-repo", "exact", observedAt),
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: intentWriter,
		Now:                        func() time.Time { return observedAt },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-code-import",
		ScopeID:      "git:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	if len(intentWriter.rows) != 1 {
		t.Fatalf("crossrepo.RepoDependencyIntentWriter calls = %d, want 1", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 1 {
		t.Fatalf("enqueued intents = %d, want 1", len(rows))
	}
	if got := rows[0].Payload["evidence_source"]; got != codeImportEvidenceSource {
		t.Errorf("evidence_source = %v, want %q", got, codeImportEvidenceSource)
	}
	if got := rows[0].Payload["repo_id"]; got != "consumer-repo" {
		t.Errorf("repo_id = %v, want consumer-repo", got)
	}
	if got := rows[0].Payload["target_repo_id"]; got != "owner-repo" {
		t.Errorf("target_repo_id = %v, want owner-repo", got)
	}
}

// TestCodeImportRepoEdgeHandlerQuarantinesMalformedOwnershipCorrelation proves
// a malformed persisted reducer_package_ownership_correlation fact is counted
// as input_invalid without dropping a valid sibling ownership fact from the
// same batch.
func TestCodeImportRepoEdgeHandlerQuarantinesMalformedOwnershipCorrelation(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	packageID := "npm://registry.npmjs.org/express"
	loader := &stubCodeImportFactLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
		},
		ownershipFacts: []facts.Envelope{
			packageRegistryPackageFact(packageID, "npm", "express", "", observedAt),
			{
				FactID:        "ownership:missing-package",
				FactKind:      correlation.PackageOwnershipFactKind,
				ObservedAt:    observedAt,
				StableFactKey: "ownership:missing-package",
				Payload: map[string]any{
					"repository_id": "ignored-owner",
					"outcome":       "exact",
				},
			},
			codeImportOwnershipCorrelationFact(packageID, "owner-repo", "exact", observedAt),
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: intentWriter,
		Now:                        func() time.Time { return observedAt },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-code-import",
		ScopeID:      "git:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if got := result.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
	}
	if len(intentWriter.rows) != 1 {
		t.Fatalf("crossrepo.RepoDependencyIntentWriter calls = %d, want 1", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 1 {
		t.Fatalf("enqueued intents = %d, want 1", len(rows))
	}
	if got := rows[0].Payload["target_repo_id"]; got != "owner-repo" {
		t.Errorf("target_repo_id = %v, want owner-repo", got)
	}
}

// TestCodeImportRepoEdgeHandlerRejectsWrongDomain proves the handler refuses an
// intent for any other domain.
func TestCodeImportRepoEdgeHandlerRejectsWrongDomain(t *testing.T) {
	t.Parallel()

	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 &stubCodeImportFactLoader{},
		OwnershipLoader:            &stubCodeImportFactLoader{},
		RepoDependencyIntentWriter: &recordingRepoDependencyIntentWriter{},
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{Domain: reducercontract.DomainPackageSourceCorrelation}); err == nil {
		t.Fatal("Handle() error = nil, want non-nil for wrong domain")
	}
}

// TestCodeImportRepoEdgeHandlerNoOpWithoutWiring proves the handler is a no-op
// (no intents) when the intent writer or ownership loader is absent, keeping
// fact-only profiles unaffected.
func TestCodeImportRepoEdgeHandlerNoOpWithoutWiring(t *testing.T) {
	t.Parallel()

	loader := &stubCodeImportFactLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
		},
	}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:      loader,
		OwnershipLoader: loader,
		// crossrepo.RepoDependencyIntentWriter intentionally nil.
	}
	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-noop",
		ScopeID:      "git:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
}

// TestCodeImportRepoEdgeHandlerSkipsUnresolvedImport proves that an import
// with no matching owner produces no upsert edge, but does enqueue a
// retract-only refresh intent so any stale projection/code-imports DEPENDS_ON
// edge from a prior generation is cleaned up (P1 retract behaviour).
func TestCodeImportRepoEdgeHandlerSkipsUnresolvedImport(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	loader := &stubCodeImportFactLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"unowned-pkg"}),
		},
		ownershipFacts: []facts.Envelope{
			packageRegistryPackageFact("npm://registry.npmjs.org/express", "npm", "express", "", observedAt),
			codeImportOwnershipCorrelationFact("npm://registry.npmjs.org/express", "owner-repo", "exact", observedAt),
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: intentWriter,
		Now:                        func() time.Time { return observedAt },
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-unresolved",
		ScopeID:      "git:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	// One refresh/retract call is expected: the consumer is present with imports
	// but resolves no owner, so the handler emits a retract-only intent to drop
	// any stale code-import edge from a prior generation.
	if len(intentWriter.rows) != 1 {
		t.Fatalf("crossrepo.RepoDependencyIntentWriter calls = %d, want 1 (refresh/retract for unresolved import)", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 1 {
		t.Fatalf("enqueued intents = %d, want 1 refresh/retract intent", len(rows))
	}
	if got := payloadcore.AnyToString(rows[0].Payload["action"]); got != "retract" {
		t.Errorf("action = %q, want retract", got)
	}
}

// TestCodeImportRepoEdgeHandlerEmitsRefreshIntentWhenOwnerlessFullSnapshot
// proves the handler calls BuildCodeImportRepoEdgeRefreshIntents and enqueues
// the resulting retract-only intent when a full snapshot produces zero upserts
// but at least one consumer repo appears in the file facts (issue #3651, P1).
// Without this fix the stale projection/code-imports DEPENDS_ON edge from a
// prior generation stays graph-visible forever.
func TestCodeImportRepoEdgeHandlerEmitsRefreshIntentWhenOwnerlessFullSnapshot(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	// File facts present a consumer with an import, but the ownership facts
	// resolve to no owner for any package in this scope.
	loader := &stubCodeImportFactLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"vanished-pkg"}),
		},
		ownershipFacts: []facts.Envelope{
			// ownership facts exist for a different package — none resolve vanished-pkg
			packageRegistryPackageFact("npm://registry.npmjs.org/other-pkg", "npm", "other-pkg", "", observedAt),
			codeImportOwnershipCorrelationFact("npm://registry.npmjs.org/other-pkg", "other-repo", "exact", observedAt),
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: intentWriter,
		Now:                        func() time.Time { return observedAt },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-refresh",
		ScopeID:      "git:consumer-repo",
		GenerationID: "gen-refresh",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	if len(intentWriter.rows) != 1 {
		t.Fatalf("crossrepo.RepoDependencyIntentWriter calls = %d, want 1 (refresh intent)", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 1 {
		t.Fatalf("enqueued intents = %d, want 1 refresh/retract intent", len(rows))
	}
	row := rows[0]
	if got := payloadcore.AnyToString(row.Payload["action"]); got != "retract" {
		t.Errorf("action = %q, want retract", got)
	}
	if got := payloadcore.AnyToString(row.Payload["evidence_source"]); got != codeImportEvidenceSource {
		t.Errorf("evidence_source = %q, want %q", got, codeImportEvidenceSource)
	}
	if got := payloadcore.AnyToString(row.Payload["repo_id"]); got != "consumer-repo" {
		t.Errorf("repo_id = %q, want consumer-repo", got)
	}
}

// spanCapturingTracer delegates to an SDK tracer while retaining every
// started span so a test can inspect attributes mid-flight, before End.
type spanCapturingTracer struct {
	trace.Tracer
	mu    sync.Mutex
	spans []trace.Span
}

func (t *spanCapturingTracer) Start(
	ctx context.Context,
	name string,
	opts ...trace.SpanStartOption,
) (context.Context, trace.Span) {
	ctx, span := t.Tracer.Start(ctx, name, opts...)
	t.mu.Lock()
	t.spans = append(t.spans, span)
	t.mu.Unlock()
	return ctx, span
}

func (t *spanCapturingTracer) latest() trace.Span {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.spans) == 0 {
		return nil
	}
	return t.spans[len(t.spans)-1]
}

// hangingOwnershipLoader serves the scope-local file facts immediately and
// blocks the cross-scope ownership load until ctx is done, simulating a hang
// between the two loads (issue #11096).
type hangingOwnershipLoader struct {
	fileFacts []facts.Envelope
	entered   chan struct{}
	once      sync.Once
}

func (l *hangingOwnershipLoader) ListFacts(
	context.Context,
	string,
	string,
) ([]facts.Envelope, error) {
	return l.fileFacts, nil
}

func (l *hangingOwnershipLoader) ListActivePackageOwnershipFacts(
	ctx context.Context,
) ([]facts.Envelope, error) {
	l.once.Do(func() { close(l.entered) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestCodeImportRepoEdgeHandlerAttributesFileLoadBeforeOwnershipHang proves
// the handler records the scope-local file-load span attribute as soon as the
// file load finishes, so a hang in the cross-scope ownership load still leaves
// the completed step attributed on the span (issue #11096).
func TestCodeImportRepoEdgeHandlerAttributesFileLoadBeforeOwnershipHang(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	loader := &hangingOwnershipLoader{
		fileFacts: []facts.Envelope{
			makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
		},
		entered: make(chan struct{}),
	}
	provider := sdktrace.NewTracerProvider()
	defer func() { _ = provider.Shutdown(context.Background()) }()
	capturing := &spanCapturingTracer{Tracer: provider.Tracer("test")}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: &recordingRepoDependencyIntentWriter{},
		Tracer:                     capturing,
		Now:                        func() time.Time { return observedAt },
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := handler.Handle(ctx, reducercontract.Intent{
			IntentID:     "intent-hang",
			ScopeID:      "git:consumer-repo",
			GenerationID: "gen-1",
			Domain:       reducercontract.DomainCodeImportRepoEdge,
		})
		done <- err
	}()

	select {
	case <-loader.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ownership load did not start")
	}

	// The file load finished before the ownership load started; its span
	// attribute must already be visible while the ownership load is hung.
	const fileLoadKey = "eshu.reducer.code_import_repo_edge.file_load_ms"
	found := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if spanHasAttribute(capturing.latest(), fileLoadKey) {
			found = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The ownership load must still be blocked: the handler must not have
	// returned while the file-load attribute was observed.
	select {
	case err := <-done:
		t.Fatalf("Handle() returned %v while the ownership load should still be hung", err)
	default:
	}
	if !found {
		t.Fatalf("span is missing %q while the ownership load hangs; the file-load cost is unattributed", fileLoadKey)
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Handle() error = nil after the hung ownership load failed, want non-nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Handle() did not return after context cancel")
	}
}

func spanHasAttribute(span trace.Span, key string) bool {
	reader, ok := span.(interface {
		Attributes() []attribute.KeyValue
	})
	if !ok || reader == nil {
		return false
	}
	for _, kv := range reader.Attributes() {
		if string(kv.Key) == key {
			return true
		}
	}
	return false
}
