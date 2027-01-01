// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// countedEdgeFake reports a fixed matched count so tests can drive the
// require_edge_endpoints deferral path.
type countedEdgeFake struct {
	fakeWriters
	matched int64
}

func (w *countedEdgeFake) WriteEdgesCounted(ctx context.Context, s generic.EdgeWriteSpec, rows []map[string]any, p generic.Provenance) (int64, error) {
	if err := w.WriteEdges(ctx, s, rows, p); err != nil {
		return 0, err
	}
	return w.matched, nil
}

// compositeEdgePack binds DECLARES to a composite-key source so edge rows
// take the FromKeys path. A node output shares the edge label to prove the
// edge identity-key lookup matches on kind and label together.
func compositeEdgePack() CompiledPack {
	return CompiledPack{
		Domain: "rp_composite_test",
		Pack: pack.Pack{Outputs: []pack.Output{
			{Kind: pack.OutputNode, Label: "DECLARES", EdgeIdentityKeys: []string{"node_decoy"}},
			{Kind: pack.OutputEdge, Label: "OTHER", EdgeIdentityKeys: []string{"other_decoy"}},
			{Kind: pack.OutputEdge, Label: "DECLARES", EdgeIdentityKeys: []string{"pattern"}},
		}},
		Edges: map[string]EdgeBinding{"DECLARES": {
			SourceLabel: "Repository", TargetLabel: "Team",
			SourceKeys: []string{"repo_id", "line"}, TargetKey: "uid",
		}},
		PropertyTypes: map[string]PropertyType{"line": PropertyTypeInt},
	}
}

func compositeEdgeBatch() []evaluator.Intent {
	return []evaluator.Intent{{
		Kind: evaluator.IntentEdge, Label: "DECLARES",
		FromKeys:   map[string]string{"repo_id": "repo-1", "line": "7"},
		To:         "team-a",
		Properties: map[string]string{"pattern": "*.go"},
	}}
}

func TestWriteGroupEdgeRowsUseCompositeSourceKeys(t *testing.T) {
	t.Parallel()
	w := &fakeWriters{}
	h := Handler{Pack: compositeEdgePack(), Edges: w}
	k := groupKey{kind: evaluator.IntentEdge, label: "DECLARES"}
	n, err := h.writeGroup(context.Background(), testIntent(1), k, compositeEdgeBatch())
	if err != nil {
		t.Fatalf("writeGroup: %v", err)
	}
	if n != 1 || len(w.edgeRows) != 1 {
		t.Fatalf("written = %d, batches = %v, want one row", n, w.edgeRows)
	}
	want := map[string]any{
		"source_repo_id": "repo-1", "source_line": int64(7),
		"target_uid": "team-a", "pattern": "*.go",
	}
	if got := w.edgeRows[0][0]; !reflect.DeepEqual(got, want) {
		t.Fatalf("edge row = %#v, want %#v", got, want)
	}
	if got := w.edgeSpecs[0].RelationshipIdentityKeys; !slices.Equal(got, []string{"pattern"}) {
		t.Fatalf("RelationshipIdentityKeys = %v, want [pattern] from the DECLARES edge output", got)
	}
}

func TestWriteGroupFailsClosedOnCompositeSourceKeyCoercion(t *testing.T) {
	t.Parallel()
	w := &fakeWriters{}
	h := Handler{Pack: compositeEdgePack(), Edges: w}
	batch := compositeEdgeBatch()
	batch[0].FromKeys["line"] = "not-an-int"
	k := groupKey{kind: evaluator.IntentEdge, label: "DECLARES"}
	if _, err := h.writeGroup(context.Background(), testIntent(1), k, batch); err == nil {
		t.Fatal("writeGroup succeeded with a non-int composite source key, want error")
	}
	if len(w.edgeRows) != 0 {
		t.Fatalf("wrote %v despite coercion failure", w.edgeRows)
	}
}

func TestWriteGroupRequireEdgeEndpointsLogsMissingCount(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	cp := compositeEdgePack()
	cp.RequireEdgeEndpoints = true
	w := &countedEdgeFake{matched: 1}
	h := Handler{Pack: cp, Edges: w, Logger: slog.New(slog.NewJSONHandler(&buf, nil))}
	batch := append(compositeEdgeBatch(), compositeEdgeBatch()...)
	batch = append(batch, compositeEdgeBatch()...)
	k := groupKey{kind: evaluator.IntentEdge, label: "DECLARES"}
	n, err := h.writeGroup(context.Background(), testIntent(1), k, batch)
	var notReady NodesNotReadyError
	if !errors.As(err, &notReady) {
		t.Fatalf("err = %v, want NodesNotReadyError", err)
	}
	if n != 1 {
		t.Fatalf("matched = %d, want 1", n)
	}
	var line struct {
		Submitted int   `json:"submitted"`
		Matched   int64 `json:"matched"`
		Missing   int64 `json:"missing"`
	}
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("decode log %q: %v", buf.String(), err)
	}
	if line.Submitted != 3 || line.Matched != 1 || line.Missing != 2 {
		t.Fatalf("log submitted/matched/missing = %d/%d/%d, want 3/1/2", line.Submitted, line.Matched, line.Missing)
	}
}
