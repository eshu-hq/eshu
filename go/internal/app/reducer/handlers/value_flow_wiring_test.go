// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu-sdk/parsercontract/analysis/interproc"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/value"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/drifted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/functions"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func TestNewValueFlowFixpointProjectorWiresCloudSinkGraphLoader(t *testing.T) {
	t.Parallel()

	componentStore := stubValueFlowFixpointComponentStore{}
	projector := newValueFlowFixpointProjector(nil, nil, nil, componentStore, stubCypherReader{}, nil, nil)
	loader, ok := projector.Loader.(value.FixpointEvidenceLoader)
	if !ok {
		t.Fatalf("projector loader = %T, want value.FixpointEvidenceLoader", projector.Loader)
	}
	if _, ok := loader.FixpointComponentStore.(stubValueFlowFixpointComponentStore); !ok {
		t.Fatalf("component store = %T, want stubValueFlowFixpointComponentStore", loader.FixpointComponentStore)
	}
	cloudLoader, ok := loader.CloudSinkSnapshotLoader.(value.GraphCloudSinkTargetLoader)
	if !ok {
		t.Fatalf("cloud sink loader = %T, want value.GraphCloudSinkTargetLoader", loader.CloudSinkSnapshotLoader)
	}
	if _, ok := cloudLoader.Graph.(stubCypherReader); !ok {
		t.Fatalf("cloud sink graph reader = %T, want stubCypherReader", cloudLoader.Graph)
	}
}

type stubValueFlowFixpointComponentStore struct{}

func (stubValueFlowFixpointComponentStore) LoadValueFlowFixpointComponents(
	context.Context,
	[]string,
) (map[string]interproc.Result, error) {
	return nil, nil
}

func (stubValueFlowFixpointComponentStore) StoreValueFlowFixpointComponents(
	context.Context,
	map[string]interproc.Result,
) error {
	return nil
}

func TestBuildCodeEvidenceAndDriftHandlersWireCodeSubpackages(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{}
	factStore := *factstore.NewFactStore(database)
	driftHandlers := BuildDriftHandlers(database, nil, nil, nil, func(string) string { return "" })
	if _, ok := driftHandlers.DriftedCandidateLoader.(drifted.PostgresCodeDriftedEvidenceLoader); !ok {
		t.Fatalf("DriftedCandidateLoader = %T, want drifted.PostgresCodeDriftedEvidenceLoader", driftHandlers.DriftedCandidateLoader)
	}

	codeHandlers := BuildCodeEvidenceHandlers(database, factStore, graph.CanonicalWriters{}, stubCypherReader{}, nil)
	if _, ok := codeHandlers.CodeTaintEvidenceLoader.(valueflow.TaintEvidenceLoader); !ok {
		t.Fatalf("CodeTaintEvidenceLoader = %T, want valueflow.TaintEvidenceLoader", codeHandlers.CodeTaintEvidenceLoader)
	}
	if _, ok := codeHandlers.CodeInterprocEvidenceLoader.(valueflow.InterprocEvidenceLoader); !ok {
		t.Fatalf("CodeInterprocEvidenceLoader = %T, want valueflow.InterprocEvidenceLoader", codeHandlers.CodeInterprocEvidenceLoader)
	}
	if _, ok := codeHandlers.CodeFunctionSummaryLoader.(functions.SummaryFactLoader); !ok {
		t.Fatalf("CodeFunctionSummaryLoader = %T, want functions.SummaryFactLoader", codeHandlers.CodeFunctionSummaryLoader)
	}
	if _, ok := codeHandlers.CodeFunctionSourceLoader.(functions.SourceFactLoader); !ok {
		t.Fatalf("CodeFunctionSourceLoader = %T, want functions.SourceFactLoader", codeHandlers.CodeFunctionSourceLoader)
	}
	if _, ok := codeHandlers.CodeFunctionGraphIDLoader.(functions.SummaryFactLoader); !ok {
		t.Fatalf("CodeFunctionGraphIDLoader = %T, want functions.SummaryFactLoader", codeHandlers.CodeFunctionGraphIDLoader)
	}
	if _, ok := codeHandlers.CodeFunctionSummaryWriter.(functions.FunctionSummaryStore); !ok {
		t.Fatalf("CodeFunctionSummaryWriter = %T, want functions.FunctionSummaryStore", codeHandlers.CodeFunctionSummaryWriter)
	}
	if _, ok := codeHandlers.CodeFunctionSourceWriter.(functions.FunctionSourceStore); !ok {
		t.Fatalf("CodeFunctionSourceWriter = %T, want functions.FunctionSourceStore", codeHandlers.CodeFunctionSourceWriter)
	}
	if _, ok := codeHandlers.CodeFunctionGraphIDWriter.(functions.FunctionGraphIDStore); !ok {
		t.Fatalf("CodeFunctionGraphIDWriter = %T, want functions.FunctionGraphIDStore", codeHandlers.CodeFunctionGraphIDWriter)
	}
	if codeHandlers.AdvisoryGroupWinnersReader == nil {
		t.Fatal("AdvisoryGroupWinnersReader = nil, want wired winners reader")
	}
}
