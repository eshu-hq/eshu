// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"testing"
	"time"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestNewSupplyChainGraphProjectorWritesThroughTheReducerExecutor proves the
// production constructors main.go wires bind the #12258 graph projector to
// the canonical graph writer, which executes on the reducer Neo4j executor,
// and that the same writer serves the advisory group impact edges.
func TestNewSupplyChainGraphProjectorWritesThroughTheReducerExecutor(t *testing.T) {
	t.Parallel()

	rec := &infraSearchKeyRecorder{}
	writers := appgraph.NewCanonicalWriters(rec, nil, 0, nil, nil, search.On)
	if writers.SupplyChain == nil {
		t.Fatal("canonical graph writers carry no supply-chain writer")
	}
	inst := &telemetry.Instruments{}
	projector := handlers.NewSupplyChainGraphProjector(writers, inst)
	if projector.Writer != writers.SupplyChain || projector.Instruments != inst {
		t.Fatalf("projector = %+v, want the canonical supply-chain writer and the instruments", projector)
	}
	_, err := projector.Writer.WriteCICDGraph(context.Background(), graphmodel.Write{
		Family: graphmodel.FamilyCICD, ScopeID: "s", GenerationID: "g",
		Nodes: []graphmodel.Node{{Label: graphmodel.LabelCIRun, ID: "ci_run:p:1:1", Fence: graphmodel.Fence{Token: 1, ObservedAt: time.Unix(1, 0)}}},
	})
	if err != nil || len(rec.calls) == 0 {
		t.Fatalf("write err = %v, executed %d statements, want the reducer executor to run them", err, len(rec.calls))
	}
}
