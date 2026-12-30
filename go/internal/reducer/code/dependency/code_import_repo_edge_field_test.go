// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// makeCodeImportFileEnvelopeEntries builds a file-kind envelope whose
// parsed_file_data.imports[] carry the given raw entry maps verbatim. Unlike
// makeCodeImportFileEnvelope (which only sets "source"), this lets a test model
// the real per-language parser shape: Go emits the import path under "name" with
// no "source"; JS/TS/Python emit "name"=imported symbol and "source"=module.
func makeCodeImportFileEnvelopeEntries(repoID, relPath, language string, entries []map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: factload.FactKindFile,
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": relPath,
			"language":      language,
			"parsed_file_data": map[string]any{
				"imports": entries,
			},
		},
	}
}

// TestCodeImportResolvesGoNameOnlyImport guards #3870: the Go parser emits an
// import as {"name": "<module path>", "lang": "go"} with no "source" field, so a
// resolver that reads only "source"/"resolved_source" never resolves Go imports.
// The import path is under "name" and must resolve to the owning repo.
func TestCodeImportResolvesGoNameOnlyImport(t *testing.T) {
	t.Parallel()

	owners := codeImportTestOwners() // {"gomod","github.com/gin-gonic/gin"} -> repo-gin
	envelopes := []facts.Envelope{
		makeCodeImportFileEnvelopeEntries("consumer-repo-a", "main.go", "go", []map[string]any{
			{"name": "github.com/gin-gonic/gin", "lang": "go"},
		}),
	}

	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-go-name",
		GenerationID:  "gen-go-name",
		SourceRunID:   "code_import_repo_dependency:scope-go-name",
		CreatedAt:     time.Now(),
		FileEnvelopes: envelopes,
		Owners:        owners,
	}
	intents := BuildCodeImportRepoDependencyIntents(input)
	if len(intents) != 1 {
		t.Fatalf("len(intents) = %d, want 1 (go import path under \"name\" must resolve)", len(intents))
	}
	if got := intents[0].Payload["target_repo_id"]; got != "repo-gin" {
		t.Fatalf("target_repo_id = %v, want %q", got, "repo-gin")
	}
}

// TestCodeImportPrefersModuleSourceOverSymbolName guards the regression risk in
// the #3870 fix: for JS/TS/Python, "name" is the imported SYMBOL and "source" is
// the module. The resolver must key on the module ("source"), never the symbol —
// reading "name" first would drop the real edge and could fabricate a false one
// if a symbol name collides with a package name.
func TestCodeImportPrefersModuleSourceOverSymbolName(t *testing.T) {
	t.Parallel()

	owners := codeImportTestOwners() // {"npm","express"} -> repo-express; no owner named "Router"
	envelopes := []facts.Envelope{
		// import { Router } from "express"  ->  name="Router" (symbol), source="express" (module)
		makeCodeImportFileEnvelopeEntries("consumer-repo-b", "src/app.js", "javascript", []map[string]any{
			{"name": "Router", "source": "express"},
		}),
	}

	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-js-symbol",
		GenerationID:  "gen-js-symbol",
		SourceRunID:   "code_import_repo_dependency:scope-js-symbol",
		CreatedAt:     time.Now(),
		FileEnvelopes: envelopes,
		Owners:        owners,
	}
	intents := BuildCodeImportRepoDependencyIntents(input)
	if len(intents) != 1 {
		t.Fatalf("len(intents) = %d, want 1 (module \"source\" must resolve, not symbol \"name\")", len(intents))
	}
	if got := intents[0].Payload["target_repo_id"]; got != "repo-express" {
		t.Fatalf("target_repo_id = %v, want %q (resolved from module, not symbol)", got, "repo-express")
	}
}

type projectedCodeImportFileLoader struct {
	stubCodeImportFactLoader
	projectedFiles []facts.Envelope
	projectedErr   error
	projectedCalls int
	fullListCalls  int
}

func (l *projectedCodeImportFileLoader) ListFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error) {
	l.fullListCalls++
	return l.stubCodeImportFactLoader.ListFacts(ctx, scopeID, generationID)
}

func (l *projectedCodeImportFileLoader) ListScopeCodeImportFileFacts(
	_ context.Context,
	_ string,
	_ string,
) ([]facts.Envelope, error) {
	l.projectedCalls++
	if l.projectedErr != nil {
		return nil, l.projectedErr
	}
	return l.projectedFiles, nil
}

func TestCodeImportRepoEdgeHandlerUsesProjectedFileLoader(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	packageID := "npm://registry.npmjs.org/express"
	loader := &projectedCodeImportFileLoader{
		stubCodeImportFactLoader: stubCodeImportFactLoader{
			ownershipFacts: []facts.Envelope{
				packageRegistryPackageFact(packageID, "npm", "express", "", observedAt),
				codeImportOwnershipCorrelationFact(packageID, "repo-express", "exact", observedAt),
			},
		},
		projectedFiles: []facts.Envelope{
			makeCodeImportFileEnvelopeEntries("consumer-repo", "src/app.js", "javascript", []map[string]any{
				{"name": "Router", "source": "express"},
			}),
		},
	}
	writer := &recordingRepoDependencyIntentWriter{}
	provider := sdktrace.NewTracerProvider()
	defer func() { _ = provider.Shutdown(context.Background()) }()
	capturing := &spanCapturingTracer{Tracer: provider.Tracer("test")}

	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		RepoDependencyIntentWriter: writer,
		Tracer:                     capturing,
		Now:                        func() time.Time { return observedAt },
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-projected",
		ScopeID:      "git-repository-scope:repository:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", res.Status, reducercontract.ResultStatusSucceeded)
	}
	if loader.projectedCalls != 1 || loader.fullListCalls != 0 {
		t.Fatalf("calls = (projected=%d, full=%d), want (1, 0)", loader.projectedCalls, loader.fullListCalls)
	}
	if len(writer.rows) != 1 || len(writer.rows[0]) != 1 || writer.rows[0][0].Payload["target_repo_id"] != "repo-express" {
		t.Fatalf("written intents = %+v, want 1 edge to repo-express", writer.rows)
	}
	reader, ok := capturing.latest().(interface{ Attributes() []attribute.KeyValue })
	if !ok || reader == nil {
		t.Fatal("expected span attribute reader")
	}
	var gotMode string
	for _, kv := range reader.Attributes() {
		if string(kv.Key) == "eshu.reducer.code_import_repo_edge.file_load_mode" {
			gotMode = kv.Value.AsString()
		}
	}
	if gotMode != "projected_file_payload" {
		t.Fatalf("file_load_mode span attr = %q, want %q", gotMode, "projected_file_payload")
	}

	// Projected loader errors classify via factload.ClassifyFactLoadError and wrap cleanly.
	loader.projectedErr = io.ErrUnexpectedEOF
	_, err = handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-projected-err",
		ScopeID:      "git-repository-scope:repository:consumer-repo",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainCodeImportRepoEdge,
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("projected error = %v, want io.ErrUnexpectedEOF", err)
	}
	var classified interface {
		Retryable() bool
		FailureClass() string
	}
	if !errors.As(err, &classified) || !classified.Retryable() || classified.FailureClass() != "fact_load_transient" {
		t.Fatalf("projected error = %v, want classified retryable fact_load_transient error", err)
	}
}
