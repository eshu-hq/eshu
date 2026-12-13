// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/crossrepo"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// recordingRepoDependencyIntentWriter is a minimal family-local fake
// satisfying crossrepo.RepoDependencyIntentWriter. The reducer root keeps its
// own copy for the staying cross-repo and code-import tests
// (cross_repo_test_doubles_test.go); Go test files cannot share unexported
// symbols across a package boundary, so this family test keeps a local copy
// (issue #6061).
type recordingRepoDependencyIntentWriter struct {
	rows [][]sharedintent.Row
}

func (r *recordingRepoDependencyIntentWriter) UpsertIntents(_ context.Context, rows []sharedintent.Row) error {
	r.rows = append(r.rows, append([]sharedintent.Row(nil), rows...))
	return nil
}

var _ crossrepo.RepoDependencyIntentWriter = (*recordingRepoDependencyIntentWriter)(nil)

// TestPackageSourceHandlerEmitsRefreshIntentWhenOwnerDisappears proves
// the handler wires BuildPackageConsumptionRepoEdgeRefreshIntents into the shared
// repo-dependency lane: a consumer that declares a package dependency whose owner
// cannot be resolved this generation must enqueue a refresh/retract intent so any
// package-consumption edge it held in a prior generation is removed instead of
// left orphaned (issue #3579, review comment 3455350032).
func TestPackageSourceHandlerEmitsRefreshIntentWhenOwnerDisappears(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC)
	loader := &stubPackageSourceFactLoader{
		// Package exists with a source hint, but no repository fact matches the
		// hint, so ownership stays unresolved while consumption is declared.
		scopeFacts: []facts.Envelope{
			packageRegistryPackageFact(
				"pkg:npm://registry.example/orphan-api",
				"npm",
				"orphan-api",
				"",
				observedAt,
			),
			packageSourceHintFact(
				"pkg:npm://registry.example/orphan-api",
				"repository",
				"https://github.com/acme/orphan-api",
				observedAt,
			),
		},
		manifestDependencies: []facts.Envelope{
			packageManifestDependencyFact(
				"repo-consumer",
				"consumer",
				"package.json",
				"orphan-api",
				"npm",
				"^1.0.0",
				observedAt,
			),
		},
	}
	intentWriter := &recordingRepoDependencyIntentWriter{}
	handler := PackageSourceHandler{
		FactLoader:                 loader,
		Writer:                     &recordingPackageWriter{},
		RepoDependencyIntentWriter: intentWriter,
		Now:                        func() time.Time { return observedAt },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:        "intent-orphan",
		ScopeID:         "package-registry:npm:orphan-api",
		GenerationID:    "generation-2",
		SourceSystem:    "package_registry",
		Domain:          reducercontract.DomainPackageSourceCorrelation,
		Cause:           "package registry source hints observed",
		RelatedScopeIDs: []string{"package-registry:npm:orphan-api"},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Handle().Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	if len(intentWriter.rows) != 1 {
		t.Fatalf("RepoDependencyIntentWriter calls = %d, want 1", len(intentWriter.rows))
	}
	rows := intentWriter.rows[0]
	if len(rows) != 1 {
		t.Fatalf("enqueued intents = %d, want 1 refresh/retract intent", len(rows))
	}
	row := rows[0]
	if got := payloadcore.AnyToString(row.Payload["action"]); got != "retract" {
		t.Fatalf("intent action = %q, want retract", got)
	}
	if got := payloadcore.AnyToString(row.Payload["evidence_source"]); got != PackageConsumptionEvidenceSource {
		t.Fatalf("intent evidence_source = %q, want %q", got, PackageConsumptionEvidenceSource)
	}
	if got := payloadcore.AnyToString(row.Payload["repo_id"]); got != "repo-consumer" {
		t.Fatalf("intent repo_id = %q, want repo-consumer", got)
	}
	// The refresh intent must carry the stable scope-only source-run id so it
	// targets the same acceptance unit a prior generation's upsert wrote.
	if want := packageConsumptionRepoEdgeSourceRunID("package-registry:npm:orphan-api", "generation-2"); row.SourceRunID != want {
		t.Fatalf("intent SourceRunID = %q, want %q", row.SourceRunID, want)
	}
}

// ReplaceRepoDependencyGenerationIntents forwards the replace's rows to
// UpsertIntents; this double does not model same-generation pruning.
func (r *recordingRepoDependencyIntentWriter) ReplaceRepoDependencyGenerationIntents(
	ctx context.Context,
	req crossrepo.RepoDependencyGenerationReplace,
) (crossrepo.RepoDependencyGenerationReplaceResult, error) {
	rows := append(append([]sharedintent.Row(nil), req.RetractRows...), req.Rows...)
	if len(rows) == 0 {
		return crossrepo.RepoDependencyGenerationReplaceResult{}, nil
	}
	return crossrepo.RepoDependencyGenerationReplaceResult{}, r.UpsertIntents(ctx, rows)
}
