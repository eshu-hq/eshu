// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	runtimedeclarationv1 "github.com/eshu-hq/eshu-sdk/factschema/runtimedeclaration/v1"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type replayRulePackReader struct {
	envs []facts.Envelope
}

func (r *replayRulePackReader) WithSnapshot(_ context.Context, read func(rulepack.FactReader) error) error {
	return read(r)
}

func (r *replayRulePackReader) ListFactsByKind(_ context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, env := range r.envs {
		if (env.ScopeID == "" || env.ScopeID == scopeID) &&
			(env.GenerationID == "" || env.GenerationID == generationID) &&
			slices.Contains(factKinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

func (r *replayRulePackReader) ListActiveFactsByKinds(_ context.Context, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, env := range r.envs {
		if slices.Contains(factKinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type replayRulePackWriters struct {
	nodeRows []map[string]any
	edgeRows []map[string]any
}

func (w *replayRulePackWriters) WriteNodesCounted(_ context.Context, _ generic.NodeWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.nodeRows = append(w.nodeRows, rows...)
	return int64(len(rows)), nil
}

func (w *replayRulePackWriters) RetractNodesByScope(context.Context, generic.NodeRetractSpec) error {
	return nil
}

func (w *replayRulePackWriters) RetractNodesByRepoIDs(context.Context, generic.NodeRepoRetractSpec, []string) error {
	return nil
}

func (w *replayRulePackWriters) RetractNodesByRepoPaths(context.Context, generic.NodeRepoRetractSpec, map[string][]string) error {
	return nil
}

func (w *replayRulePackWriters) WriteEdges(_ context.Context, _ generic.EdgeWriteSpec, rows []map[string]any, _ generic.Provenance) error {
	w.edgeRows = append(w.edgeRows, rows...)
	return nil
}

func (w *replayRulePackWriters) WriteEdgesCounted(_ context.Context, _ generic.EdgeWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.edgeRows = append(w.edgeRows, rows...)
	return int64(len(rows)), nil
}

func (w *replayRulePackWriters) RetractEdges(context.Context, generic.EdgeRetractSpec) error {
	return nil
}

func (w *replayRulePackWriters) RetractEdgesByRepoIDs(context.Context, generic.EdgeRepoRetractSpec, []string) error {
	return nil
}

func (w *replayRulePackWriters) RetractEdgesByTargetRepoPaths(context.Context, generic.EdgeRepoRetractSpec, map[string][]string) error {
	return nil
}

func (w *replayRulePackWriters) WriteAdmissionDecisions(context.Context, []decision.AdmissionDecisionWrite) error {
	return nil
}

func replayBundledRulePack(t *testing.T, domain reducercontract.Domain, scopeID string, envs []facts.Envelope) *replayRulePackWriters {
	t.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	var cp rulepack.CompiledPack
	found := false
	for _, p := range packs {
		if p.Domain == domain {
			cp = p
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("bundled pack for domain %q not found", domain)
	}
	w := &replayRulePackWriters{}
	h := rulepack.Handler{
		Pack:            cp,
		Reader:          &replayRulePackReader{envs: envs},
		Nodes:           w,
		Edges:           w,
		AdmissionWriter: w,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return true, nil
		},
	}
	intent := replayIntent(domain, scopeID, nil)
	if _, err := h.Handle(drainContext(), intent); err != nil {
		t.Fatalf("rulepack %s Handle: %v", domain, err)
	}
	return w
}

// runtimeDeclarationReplayCase proves replaying the same
// runtime_declaration.version facts through the bundled rule pack writes
// byte-identical rows under the same five-part declaration key (#8816).
func runtimeDeclarationReplayCase() idempotencyReplayCase {
	return idempotencyReplayCase{
		domain: DomainRuntimeDeclarationProjection,
		run: func(t *testing.T) []idempotencyRow {
			t.Helper()
			w := replayBundledRulePack(t, DomainRuntimeDeclarationProjection, "scope-runtime", fencedFacts(runtimeDeclarationReplayFacts(t)))
			out := make([]idempotencyRow, 0, len(w.nodeRows))
			for _, row := range w.nodeRows {
				out = append(out, idempotencyRow{
					identity: fmt.Sprintf("%v|%v|%v|%v|%v",
						row["repo_id"], row["relative_path"], row["line_number"], row["runtime"], row["order_index"]),
					contents: stableRowContents(row),
				})
			}
			return out
		},
	}
}

func runtimeDeclarationReplayFacts(t *testing.T) []facts.Envelope {
	t.Helper()
	major := 20
	out := []facts.Envelope{{
		FactID: "repo-rt-fact", FactKind: "repository",
		ScopeID: "scope-runtime", GenerationID: "gen-1", SourceConfidence: facts.SourceConfidenceObserved,
		Payload: map[string]any{"repo_id": "repo-rt"},
	}}
	for order, raw := range []string{"20.11.1", "lts/iron"} {
		version := runtimedeclarationv1.Version{
			RepoID: "repo-rt", RelativePath: ".tool-versions", ScopeDir: ".", LineNumber: 1, OrderIndex: order,
			SourceKind: "tool_versions", Runtime: "node", RawSpec: raw, SpecKind: runtimedeclarationv1.SpecKindAlias,
		}
		if order == 0 {
			version.SpecKind = runtimedeclarationv1.SpecKindExact
			version.VersionMajor = &major
		}
		payload, err := factschema.EncodeRuntimeDeclarationVersion(version)
		if err != nil {
			t.Fatalf("encode runtime declaration: %v", err)
		}
		out = append(out, facts.Envelope{
			FactID:           fmt.Sprintf("rd-fact-%d", order),
			ScopeID:          "scope-runtime",
			GenerationID:     "gen-1",
			FactKind:         facts.RuntimeDeclarationVersionFactKind,
			SchemaVersion:    facts.RuntimeDeclarationSchemaVersionV1,
			SourceConfidence: facts.SourceConfidenceObserved,
			Payload:          payload,
		})
	}
	return out
}
