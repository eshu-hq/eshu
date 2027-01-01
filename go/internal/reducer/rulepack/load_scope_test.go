// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// scopedReader answers like the real reader: ListFactsByKind is fenced to one
// scope and generation, ListActiveFactsByKinds spans every scope.
type scopedReader struct {
	envs []facts.Envelope
}

func (r *scopedReader) WithSnapshot(_ context.Context, read func(FactReader) error) error {
	return read(r)
}

func (r *scopedReader) ListFactsByKind(_ context.Context, scopeID, generationID string, _ []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if e.ScopeID == scopeID && e.GenerationID == generationID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r *scopedReader) ListActiveFactsByKinds(context.Context, []string) ([]facts.Envelope, error) {
	return r.envs, nil
}

func scoped(e facts.Envelope, scope, gen string) facts.Envelope {
	e.ScopeID, e.GenerationID = scope, gen
	return e
}

// crossTargetPack is the pilot pack with its target input read cross-scope, so
// aws_s3_bucket feeds both a same_scope and a cross_scope input.
func crossTargetPack(t *testing.T) CompiledPack {
	t.Helper()
	p, _ := pilotPack(t)
	p.Inputs[1].Scope = pack.ScopeCross
	cp, err := Compile(p, pilotEntry(), SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cp
}

func TestHandlerSharedKindKeepsScopeAndGenerationOwnership(t *testing.T) {
	t.Parallel()
	r := &scopedReader{envs: []facts.Envelope{
		scoped(bucket("f-a", "a", "arn:a", "b"), "scope-1", "gen-2"),
		scoped(bucket("f-old", "old", "arn:old", "b"), "scope-1", "gen-1"), // superseded generation
		scoped(bucket("f-b", "b", "arn:b", ""), "scope-2", "gen-9"),        // foreign scope, cross_scope target
		scoped(bucket("f-c", "c", "arn:c", "a"), "scope-2", "gen-9"),       // foreign scope must not become a source
	}}
	w := &fakeWriters{}
	h := newHandler(t, &fakeReader{}, w)
	h.Pack, h.Reader = crossTargetPack(t), r
	if _, err := h.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 1 {
		t.Fatalf("edge writes = %v, want exactly scope-1's own a->b", w.edgeRows)
	}
	if row := w.edgeRows[0][0]; row["source_uid"] != "arn:a" || row["target_uid"] != "arn:b" {
		t.Fatalf("edge row = %v, want arn:a -> arn:b", row)
	}
	for _, p := range w.provs {
		if p.ScopeID != "scope-1" || p.GenerationID != "gen-2" {
			t.Fatalf("provenance = %+v, want scope-1/gen-2", p)
		}
	}
	for _, d := range w.admitted {
		for _, sh := range d.Decision.SourceHandles {
			if sh.ID == "f-c" || sh.ID == "f-old" {
				t.Fatalf("decision read %s, which scope-1/gen-2 must not own", sh.ID)
			}
		}
	}
}
