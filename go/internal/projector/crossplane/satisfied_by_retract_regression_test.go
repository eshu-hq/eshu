// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	crossplanereducer "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/crossplane"
)

// staticSatisfactionFactLoader serves one fixed envelope set to the
// crossplane satisfied-by handler, mirroring the base factload contract.
type staticSatisfactionFactLoader struct {
	envelopes []facts.Envelope
}

func (l staticSatisfactionFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

// recordingSatisfiedByWriter captures retract and write calls so the
// regression can prove a retract ran while zero new edges were written.
type recordingSatisfiedByWriter struct {
	retractScopes [][]string
	written       []map[string]any
}

func (w *recordingSatisfiedByWriter) WriteCrossplaneSatisfiedByEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.written = append(w.written, rows...)
	return nil
}

func (w *recordingSatisfiedByWriter) RetractCrossplaneSatisfiedByEdges(_ context.Context, scopeIDs []string, _, _ string) error {
	w.retractScopes = append(w.retractScopes, scopeIDs)
	return nil
}

// satisfactionContentEntity builds a content_entity envelope both this
// package's trigger and the reducer extractor classify the same way.
func satisfactionContentEntity(uid, entityType, relPath string, metadata map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:   "fact-" + uid,
		FactKind: "content_entity",
		Payload: map[string]any{
			"entity_id":       uid,
			"entity_type":     entityType,
			"relative_path":   relPath,
			"entity_metadata": metadata,
		},
	}
}

// TestExcludedOnlyGenerationRetractsPriorSatisfiedByEdges is the Defect 5B
// end-to-end regression (#13587): generation 1 projects a production claim
// and writes one SATISFIED_BY edge; generation 2 carries only an
// excluded-path claim. The projector must still enqueue the intent, and the
// handler must retract the prior-generation edges while writing zero new
// ones. Before the fix the trigger suppressed the intent, so the handler
// never ran and the generation-1 edge stayed orphaned forever.
func TestExcludedOnlyGenerationRetractsPriorSatisfiedByEdges(t *testing.T) {
	t.Parallel()

	xrd := satisfactionContentEntity("xrd:rds", "CrossplaneXRD", "apis/database/xrd.yaml", map[string]any{
		"group": "database.example.org", "kind": "XPostgreSQL", "claim_kind": "PostgreSQL",
	})
	claimMeta := map[string]any{"api_version": "database.example.org/v1", "kind": "PostgreSQL"}

	excludedClaimPaths := []string{
		"tests/claim.yaml",
		"pkg/test/claim.yaml",
		"example/xr.yaml",
		"claims/rds-patch.yaml",
	}
	for _, excludedPath := range excludedClaimPaths {
		t.Run(excludedPath, func(t *testing.T) {
			t.Parallel()

			// Generation 1: production claim resolves to one edge.
			writer := &recordingSatisfiedByWriter{}
			handler := crossplanereducer.CrossplaneSatisfiedByMaterializationHandler{
				FactLoader: staticSatisfactionFactLoader{envelopes: []facts.Envelope{
					xrd, satisfactionContentEntity("k8s:claim", "K8sResource", "claims/rds.yaml", claimMeta),
				}},
				EdgeWriter:           writer,
				PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return false, nil },
			}
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "intent-gen1", ScopeID: "scope-1", GenerationID: "gen-1",
				Domain: reducercontract.DomainCrossplaneSatisfiedByMaterialization, AttemptCount: 1,
			}); err != nil {
				t.Fatalf("generation 1 Handle error = %v", err)
			}
			if len(writer.written) != 1 {
				t.Fatalf("generation 1 wrote %d edges, want 1 SATISFIED_BY", len(writer.written))
			}
			if len(writer.retractScopes) != 0 {
				t.Fatalf("generation 1 retracted %v, want no retract on first generation", writer.retractScopes)
			}

			// Generation 2: the claim scope now carries ONLY an excluded-path
			// claim (the XRD lives in a separate scope loaded by the handler's
			// cross-scope FactLoader). Building lookup with only excludedClaim
			// ensures triggerFact cannot vacuously match on the non-excluded
			// xrd; if IsExcludedPath were restored in triggerFact, this check
			// returns ok=false and fails the test.
			excludedClaim := satisfactionContentEntity("k8s:claim", "K8sResource", excludedPath, claimMeta)
			lookup := projectorintent.NewFactLookup([]facts.Envelope{excludedClaim})
			if _, ok := BuildCrossplaneSatisfiedByMaterializationReducerIntent("scope-1", "gen-2", lookup); !ok {
				t.Fatalf("excluded-only generation at %q queued no intent; prior SATISFIED_BY edge would orphan", excludedPath)
			}

			writer2 := &recordingSatisfiedByWriter{}
			handler.FactLoader = staticSatisfactionFactLoader{envelopes: []facts.Envelope{xrd, excludedClaim}}
			handler.EdgeWriter = writer2
			handler.PriorGenerationCheck = func(context.Context, string, string) (bool, error) { return true, nil }
			res, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "intent-gen2", ScopeID: "scope-1", GenerationID: "gen-2",
				Domain: reducercontract.DomainCrossplaneSatisfiedByMaterialization, AttemptCount: 1,
			})
			if err != nil {
				t.Fatalf("generation 2 Handle error = %v", err)
			}
			if len(writer2.retractScopes) != 1 || len(writer2.retractScopes[0]) != 1 || writer2.retractScopes[0][0] != "scope-1" {
				t.Fatalf("generation 2 retract scopes = %v, want exactly [[scope-1]]", writer2.retractScopes)
			}
			if len(writer2.written) != 0 {
				t.Fatalf("generation 2 wrote %d edges for excluded path %q, want 0", len(writer2.written), excludedPath)
			}
			if res.CanonicalWrites != 0 {
				t.Fatalf("generation 2 CanonicalWrites = %d, want 0", res.CanonicalWrites)
			}
		})
	}
}
