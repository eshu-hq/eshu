// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// TestBuildCodeImportRepoEdgeRefreshIntentsEmitRetractForZeroOwners proves that
// when no import resolves to an owning repository (empty owner index), a
// consumer that appears in the file facts still gets a retract-only refresh
// intent so any stale projection/code-imports DEPENDS_ON edge from a prior
// generation is removed rather than left graph-visible (issue #3651, P1).
func TestBuildCodeImportRepoEdgeRefreshIntentsEmitRetractForZeroOwners(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	envelopes := []facts.Envelope{
		makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
	}
	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-retract-1",
		GenerationID:  "gen-retract-1",
		SourceRunID:   "code_import_repo_dependency:scope-retract-1",
		CreatedAt:     now,
		FileEnvelopes: envelopes,
		Owners:        codeImportOwnerIndex{}, // no owners → upsert produces nothing
	}

	rows := BuildCodeImportRepoEdgeRefreshIntents(input)

	if len(rows) != 1 {
		t.Fatalf("BuildCodeImportRepoEdgeRefreshIntents() = %d rows, want 1", len(rows))
	}
	row := rows[0]
	if got := anyToString(row.Payload["action"]); got != "retract" {
		t.Errorf("action = %q, want retract", got)
	}
	if got := anyToString(row.Payload["evidence_source"]); got != codeImportEvidenceSource {
		t.Errorf("evidence_source = %q, want %q", got, codeImportEvidenceSource)
	}
	if got := anyToString(row.Payload["repo_id"]); got != "consumer-repo" {
		t.Errorf("repo_id = %q, want consumer-repo", got)
	}
	if row.SourceRunID != input.SourceRunID {
		t.Errorf("SourceRunID = %q, want %q", row.SourceRunID, input.SourceRunID)
	}
}

// TestBuildCodeImportRepoEdgeRefreshIntentsCoveredConsumerExcluded proves that
// a consumer which resolves at least one upsert edge is NOT emitted as a
// retract-only refresh intent: the upsert intent already drives the
// refresh-first reconstruction for the codeImportEvidenceSource lane (P1).
func TestBuildCodeImportRepoEdgeRefreshIntentsCoveredConsumerExcluded(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	owners := codeImportTestOwners() // has npm/express → repo-express
	envelopes := []facts.Envelope{
		makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
	}
	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-retract-2",
		GenerationID:  "gen-retract-2",
		SourceRunID:   "code_import_repo_dependency:scope-retract-2",
		CreatedAt:     now,
		FileEnvelopes: envelopes,
		Owners:        owners,
	}

	rows := BuildCodeImportRepoEdgeRefreshIntents(input)
	if len(rows) != 0 {
		t.Errorf("BuildCodeImportRepoEdgeRefreshIntents() = %d rows, want 0 (covered consumer excluded)", len(rows))
	}
}

// TestBuildCodeImportRepoEdgeRefreshIntentsSelfOnlyConsumerRetracted proves
// that a consumer whose only resolved import is a self-reference (consumer ==
// owner) emits a refresh intent, because no upsert is produced and a prior
// cross-repo edge must be retracted (mirrors #3598 self-ref retract logic).
func TestBuildCodeImportRepoEdgeRefreshIntentsSelfOnlyConsumerRetracted(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	// consumer-repo is also the owner of express in this universe.
	owners := newCodeImportOwnerIndexForTest(map[ecoName]string{
		{"npm", "express"}: "consumer-repo",
	})
	envelopes := []facts.Envelope{
		makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
	}
	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-retract-3",
		GenerationID:  "gen-retract-3",
		SourceRunID:   "code_import_repo_dependency:scope-retract-3",
		CreatedAt:     now,
		FileEnvelopes: envelopes,
		Owners:        owners,
	}

	rows := BuildCodeImportRepoEdgeRefreshIntents(input)
	if len(rows) != 1 {
		t.Fatalf("BuildCodeImportRepoEdgeRefreshIntents() = %d rows, want 1 (self-only retracted)", len(rows))
	}
	if got := anyToString(rows[0].Payload["action"]); got != "retract" {
		t.Errorf("action = %q, want retract", got)
	}
}

// TestBuildCodeImportRepoEdgeRefreshIntentsIdempotent proves that running the
// refresh builder twice with identical input produces rows with the same intent
// IDs, keeping the downstream lane replay-safe (P1 idempotency).
func TestBuildCodeImportRepoEdgeRefreshIntentsIdempotent(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 23, 9, 0, 0, 0, time.UTC)
	envelopes := []facts.Envelope{
		makeCodeImportFileEnvelope("consumer-repo", "src/app.js", "javascript", []string{"express"}),
	}
	input := CodeImportRepoDependencyInput{
		ScopeID:       "scope-retract-idem",
		GenerationID:  "gen-retract-idem",
		SourceRunID:   "code_import_repo_dependency:scope-retract-idem",
		CreatedAt:     now,
		FileEnvelopes: envelopes,
		Owners:        codeImportOwnerIndex{},
	}

	first := BuildCodeImportRepoEdgeRefreshIntents(input)
	second := BuildCodeImportRepoEdgeRefreshIntents(input)

	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("expected 1 row each run, got first=%d second=%d", len(first), len(second))
	}
	if first[0].IntentID != second[0].IntentID {
		t.Errorf("IntentID first=%q second=%q, want equal", first[0].IntentID, second[0].IntentID)
	}
}

type stubManifestOwnerLoader struct {
	stubCodeImportFactLoader
	manifestOwners []manifestdep.OwnerDeclaration
	ownershipErr   error
	manifestErr    error
}

func (s *stubManifestOwnerLoader) ListActivePackageOwnershipFacts(
	_ context.Context,
) ([]facts.Envelope, error) {
	if s.ownershipErr != nil {
		return nil, s.ownershipErr
	}
	return s.ownershipFacts, nil
}

func (s *stubManifestOwnerLoader) ListActiveInTreeManifestOwners(
	_ context.Context,
) ([]manifestdep.OwnerDeclaration, error) {
	if s.manifestErr != nil {
		return nil, s.manifestErr
	}
	return s.manifestOwners, nil
}

func makeManifestFileEnvelope(repoID, relPath, lang, pkgMgr, depName string) facts.Envelope {
	return facts.Envelope{
		FactID:        "file:" + repoID + ":" + relPath,
		ScopeID:       "git:" + repoID,
		GenerationID:  "gen-1",
		FactKind:      factload.FactKindFile,
		StableFactKey: "file:" + repoID + ":" + relPath,
		SchemaVersion: "1.0.0",
		Payload: map[string]any{
			"repo_id":       repoID,
			"relative_path": relPath,
			"language":      lang,
			"parsed_file_data": map[string]any{
				"variables": []any{
					map[string]any{
						"name":            depName,
						"value":           "^1.0.0",
						"config_kind":     "dependency",
						"package_manager": pkgMgr,
					},
				},
			},
		},
	}
}

func TestCodeImportRepoEdgeHandlerResolvesInTreeManifestWithoutRegistryOrImports(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	loader := &stubManifestOwnerLoader{
		stubCodeImportFactLoader: stubCodeImportFactLoader{
			fileFacts: []facts.Envelope{
				makeManifestFileEnvelope("repo-mobile-app", "package.json", "json", "npm", "@acme/shared-sdk"),
				makeManifestFileEnvelope("repo-mobile-app", "pom.xml", "maven", "maven", "com.acme:core-lib"),
			},
			// Zero external package-registry ownership facts!
			ownershipFacts: nil,
		},
		manifestOwners: []manifestdep.OwnerDeclaration{
			{RepoID: "repo-shared-sdk", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
			{RepoID: "repo-core-lib", Ecosystem: "maven", PackageName: "com.acme:core-lib", RelativePath: "pom.xml"},
		},
	}
	writer := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		ManifestOwnerLoader:        loader,
		RepoDependencyIntentWriter: writer,
		Now:                        func() time.Time { return observedAt },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-manifest-only",
		ScopeID:      "git:repo-mobile-app",
		GenerationID: "gen-1",
		Domain:       DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, ResultStatusSucceeded)
	}
	if len(writer.rows) != 1 {
		t.Fatalf("writer calls = %d, want 1", len(writer.rows))
	}

	var manifestUpserts []sharedintent.Row
	for _, row := range writer.rows[0] {
		if row.Payload["evidence_source"] == manifestdep.EvidenceSource && row.Payload["action"] == "upsert" {
			manifestUpserts = append(manifestUpserts, row)
		}
	}
	if len(manifestUpserts) != 2 {
		t.Fatalf("manifest upserts = %d (%+v), want 2", len(manifestUpserts), manifestUpserts)
	}
	byTarget := map[string]sharedintent.Row{}
	for _, row := range manifestUpserts {
		byTarget[anyToString(row.Payload["target_repo_id"])] = row
	}
	if got := byTarget["repo-shared-sdk"].Payload["source_tool"]; got != "npm" {
		t.Errorf("repo-shared-sdk source_tool = %v, want npm", got)
	}
	if got := byTarget["repo-core-lib"].Payload["source_tool"]; got != "maven" {
		t.Errorf("repo-core-lib source_tool = %v, want maven", got)
	}

	// Verify defaults wiring attaches ManifestOwnerLoader automatically when FactLoader implements it.
	reg, err := NewDefaultRegistry(DefaultHandlers{
		FactLoader:                 loader,
		RepoDependencyIntentWriter: writer,
	})
	if err != nil {
		t.Fatalf("NewDefaultRegistry() error = %v", err)
	}
	def, ok := reg.Definition(DomainCodeImportRepoEdge)
	if !ok {
		t.Fatal("DomainCodeImportRepoEdge not registered")
	}
	wired, ok := def.Handler.(CodeImportRepoEdgeHandler)
	if !ok {
		t.Fatalf("handler type = %T, want CodeImportRepoEdgeHandler", def.Handler)
	}
	if wired.ManifestOwnerLoader == nil {
		t.Fatal("NewDefaultRegistry() left CodeImportRepoEdgeHandler.ManifestOwnerLoader nil")
	}
}

func TestCodeImportRepoEdgeHandlerRetractsRemovedManifestDependency(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	loader := &stubManifestOwnerLoader{
		stubCodeImportFactLoader: stubCodeImportFactLoader{
			fileFacts: []facts.Envelope{
				makeManifestFileEnvelope("repo-mobile-app", "package.json", "json", "npm", "react"),
			},
		},
		manifestOwners: []manifestdep.OwnerDeclaration{
			{RepoID: "repo-shared-sdk", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
		},
	}
	writer := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            loader,
		ManifestOwnerLoader:        loader,
		RepoDependencyIntentWriter: writer,
		Now:                        func() time.Time { return observedAt },
	}
	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-manifest-retract",
		ScopeID:      "git:repo-mobile-app",
		GenerationID: "gen-2",
		Domain:       DomainCodeImportRepoEdge,
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	foundRetract := false
	for _, row := range writer.rows[0] {
		if row.Payload["evidence_source"] == manifestdep.EvidenceSource && row.Payload["action"] == "retract" {
			foundRetract = true
		}
	}
	if !foundRetract {
		t.Fatalf("expected retract intent for %q in %+v", manifestdep.EvidenceSource, writer.rows[0])
	}
}

func TestMergeManifestOwnersIntoCodeImportIndexFailsClosedOnCollision(t *testing.T) {
	t.Parallel()

	base := newCodeImportOwnerIndexForTest(map[ecoName]string{
		{"npm", "@acme/conflict"}: "repo-registry-owner",
	})
	manifestOwners := manifestdep.BuildOwnerIndex([]manifestdep.OwnerDeclaration{
		{RepoID: "repo-manifest-owner", Ecosystem: "npm", PackageName: "@acme/conflict", RelativePath: "package.json"},
		{RepoID: "repo-unique", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
		{RepoID: "repo-dup-1", Ecosystem: "npm", PackageName: "@acme/dup-lib", RelativePath: "package.json"},
		{RepoID: "repo-dup-2", Ecosystem: "npm", PackageName: "@acme/dup-lib", RelativePath: "package.json"},
	})
	merged := mergeManifestOwnersIntoCodeImportIndex(base, manifestOwners)
	if got, status := merged.lookupStatus("npm", "@acme/shared-sdk"); status != codeImportLookupResolved || got != "repo-unique" {
		t.Errorf("unique manifest owner lookup = (%q, %v), want (repo-unique, resolved)", got, status)
	}
	if got, status := merged.lookupStatus("npm", "@acme/conflict"); status != codeImportLookupAmbiguous || got != "" {
		t.Errorf("cross-source conflict lookup = (%q, %v), want (\"\", ambiguous)", got, status)
	}
	if got, status := merged.lookupStatus("npm", "@acme/dup-lib"); status != codeImportLookupAmbiguous || got != "" {
		t.Errorf("duplicate manifest owner lookup = (%q, %v), want (\"\", ambiguous)", got, status)
	}
}

func TestCodeImportRepoEdgeHandlerRunsWithManifestOwnerLoaderOnly(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	loader := &stubManifestOwnerLoader{
		stubCodeImportFactLoader: stubCodeImportFactLoader{
			fileFacts: []facts.Envelope{
				makeManifestFileEnvelope("repo-mobile-app", "package.json", "json", "npm", "@acme/shared-sdk"),
			},
		},
		manifestOwners: []manifestdep.OwnerDeclaration{
			{RepoID: "repo-shared-sdk", Ecosystem: "npm", PackageName: "@acme/shared-sdk", RelativePath: "package.json"},
		},
	}

	writer := &recordingRepoDependencyIntentWriter{}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            nil,
		ManifestOwnerLoader:        loader,
		RepoDependencyIntentWriter: writer,
		Now:                        func() time.Time { return observedAt },
	}
	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-manifest-loader-only",
		ScopeID:      "git:repo-mobile-app",
		GenerationID: "gen-1",
		Domain:       DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.Status != ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, ResultStatusSucceeded)
	}
	if len(writer.rows) != 1 || len(writer.rows[0]) == 0 {
		t.Fatalf("expected manifest intents when OwnershipLoader is nil and ManifestOwnerLoader is wired, got %+v", writer.rows)
	}

	// With both loaders nil, the handler skips without invoking the writer.
	skippedWriter := &recordingRepoDependencyIntentWriter{}
	skippedHandler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		OwnershipLoader:            nil,
		ManifestOwnerLoader:        nil,
		RepoDependencyIntentWriter: skippedWriter,
	}
	skippedResult, err := skippedHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-both-loaders-nil",
		ScopeID:      "git:repo-mobile-app",
		GenerationID: "gen-1",
		Domain:       DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() skipped error = %v", err)
	}
	if skippedResult.Status != ResultStatusSucceeded || len(skippedWriter.rows) != 0 {
		t.Fatalf("expected skipped no-op with both loaders nil, got status=%q writes=%d", skippedResult.Status, len(skippedWriter.rows))
	}
}

func TestCodeImportRepoEdgeHandlerWrapsLoaderAndCorrelationErrors(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ownershipSentinel := errors.New("ownership store unavailable")
	manifestSentinel := errors.New("manifest owner query unavailable")

	cases := []struct {
		name    string
		loader  *stubManifestOwnerLoader
		wantErr error
	}{
		{
			name: "ownership loader error wrapped",
			loader: &stubManifestOwnerLoader{
				ownershipErr: ownershipSentinel,
			},
			wantErr: ownershipSentinel,
		},
		{
			name: "ownership correlation decode error wrapped",
			loader: &stubManifestOwnerLoader{
				stubCodeImportFactLoader: stubCodeImportFactLoader{
					ownershipFacts: []facts.Envelope{
						{
							FactID:        "ownership:unsupported-major",
							FactKind:      correlation.PackageOwnershipFactKind,
							SchemaVersion: "99.0.0",
							ObservedAt:    observedAt,
							StableFactKey: "ownership:unsupported-major",
							Payload:       map[string]any{"package_id": "npm://pkg"},
						},
					},
				},
			},
			wantErr: factschema.ErrUnsupportedSchemaMajor,
		},
		{
			name: "publication correlation decode error wrapped",
			loader: &stubManifestOwnerLoader{
				stubCodeImportFactLoader: stubCodeImportFactLoader{
					ownershipFacts: []facts.Envelope{
						{
							FactID:        "publication:unsupported-major",
							FactKind:      correlation.PackagePublicationFactKind,
							SchemaVersion: "99.0.0",
							ObservedAt:    observedAt,
							StableFactKey: "publication:unsupported-major",
							Payload:       map[string]any{"package_id": "npm://pkg"},
						},
					},
				},
			},
			wantErr: factschema.ErrUnsupportedSchemaMajor,
		},
		{
			name: "manifest owner loader error wrapped",
			loader: &stubManifestOwnerLoader{
				manifestErr: manifestSentinel,
			},
			wantErr: manifestSentinel,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler := CodeImportRepoEdgeHandler{
				FactLoader:                 tc.loader,
				OwnershipLoader:            tc.loader,
				ManifestOwnerLoader:        tc.loader,
				RepoDependencyIntentWriter: &recordingRepoDependencyIntentWriter{},
				Now:                        func() time.Time { return observedAt },
			}
			_, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-err",
				ScopeID:      "git:repo-mobile-app",
				GenerationID: "gen-1",
				Domain:       DomainCodeImportRepoEdge,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Handle() error = %v, want wrapped %v", err, tc.wantErr)
			}
		})
	}
}

func TestCodeImportRepoEdgeHandlerReportsMalformedManifestRefreshFiles(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	loader := &stubManifestOwnerLoader{
		stubCodeImportFactLoader: stubCodeImportFactLoader{
			fileFacts: []facts.Envelope{
				{
					FactID:        "file:malformed",
					FactKind:      factload.FactKindFile,
					ScopeID:       "git:repo-app",
					GenerationID:  "gen-1",
					ObservedAt:    observedAt,
					StableFactKey: "file:malformed",
					Payload: map[string]any{
						"repo_id":          "repo-app",
						"relative_path":    "package.json",
						"parsed_file_data": "not-an-object",
					},
				},
			},
		},
	}
	handler := CodeImportRepoEdgeHandler{
		FactLoader:                 loader,
		ManifestOwnerLoader:        loader,
		RepoDependencyIntentWriter: &recordingRepoDependencyIntentWriter{},
		Now:                        func() time.Time { return observedAt },
	}
	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-malformed",
		ScopeID:      "git:repo-app",
		GenerationID: "gen-1",
		Domain:       DomainCodeImportRepoEdge,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !strings.Contains(res.EvidenceSummary, "manifest_refresh_skipped_malformed_file=1") {
		t.Fatalf("EvidenceSummary = %q, want manifest_refresh_skipped_malformed_file=1", res.EvidenceSummary)
	}
}
