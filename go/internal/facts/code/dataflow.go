// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// DataflowScannedFactKind marks one scope generation in which the value-flow
	// gate (ESHU_EMIT_DATAFLOW) ran, emitted once per generation regardless of
	// whether any taint or interproc findings were produced. It carries no findings;
	// it is a reconciliation signal so the reducer projects the value-flow evidence
	// domains — and therefore retracts stale evidence — even when the current
	// generation's finding set is empty. Absent when the gate is off, so the snapshot
	// is byte-identical when value-flow emission is disabled.
	DataflowScannedFactKind = "code_dataflow_scanned"

	// DataflowFunctionFactKind identifies one parser-emitted function-level
	// dataflow record carrying bounded CFG, reaching-definition, and
	// control-dependence facts. It is exact parser evidence for API/MCP code-flow
	// readbacks, not canonical graph truth. Absent when the value-flow gate is off.
	DataflowFunctionFactKind = "code_dataflow_function"

	// DataflowSchemaVersionV1 is the schema version accepted for parser-emitted
	// code dataflow and value-flow evidence facts.
	DataflowSchemaVersionV1 = "1.0.0"
)

var dataflowFactKinds = []string{
	DataflowScannedFactKind,
	DataflowFunctionFactKind,
	TaintEvidenceFactKind,
	InterprocEvidenceFactKind,
	FunctionSummaryFactKind,
	FunctionSourceFactKind,
}

var dataflowSchemaVersions = map[string]string{
	DataflowScannedFactKind:   DataflowSchemaVersionV1,
	DataflowFunctionFactKind:  DataflowSchemaVersionV1,
	TaintEvidenceFactKind:     DataflowSchemaVersionV1,
	InterprocEvidenceFactKind: DataflowSchemaVersionV1,
	FunctionSummaryFactKind:   DataflowSchemaVersionV1,
	FunctionSourceFactKind:    DataflowSchemaVersionV1,
}

// DataflowFactKinds returns the registered code-dataflow fact kinds in emission
// order.
func DataflowFactKinds() []string {
	return slices.Clone(dataflowFactKinds)
}

// DataflowSchemaVersion returns the supported schema version for one
// code-dataflow fact kind.
func DataflowSchemaVersion(factKind string) (string, bool) {
	version, ok := dataflowSchemaVersions[factKind]
	return version, ok
}

// DataflowFamilyDeclaration is the typed fact-family contract declaration for
// the code_dataflow family. It is build-time metadata: the fact-kind-registry
// generator discovers it statically and derives the registry, shards, and
// catalog from it.
var DataflowFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "code_dataflow",
	FactDir:                "go/internal/facts/code",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "code_taint_evidence",
	ProjectionHook:         "code_taint_evidence",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "POST /api/v0/code/flow/taint-path",
	TruthProfile:           "deterministic",
	ProviderKeyIndependent: true,
	Kinds: []contract.Kind{
		{
			Kind:              "code_dataflow_function",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/code_dataflow_function.v1.schema.json",
			Disposition:       contract.DispositionReadOnly,
			NoReducerReason:   "Consumed directly by bounded API/MCP code-flow readback queries via FlowReadFactKinds; no reducer projects function-level CFG/reaching-definition records into the graph.",
			NoReducerEvidence: "go/internal/facts/code/flow_read_kinds.go; go/internal/storage/postgres/facts/store/facts_code_flow_indexes_test.go",
		},
		{
			Kind:              "code_dataflow_scanned",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/code_dataflow_scanned.v1.schema.json",
			ReadSurface:       "none",
			Disposition:       contract.DispositionProjectorOnly,
			NoReducerReason:   "Projector reconciliation marker that enqueues value-flow evidence retraction intents when a generation produces zero findings; no reducer decodes the marker itself.",
			NoReducerEvidence: "go/internal/projector/code/function_summary_reducer_intent.go; go/internal/projector/code/taint_evidence_reducer_intent.go; go/internal/projector/code/interproc_evidence_reducer_intent.go",
		},
		{
			Kind:           "code_function_source",
			ReducerDomain:  "code_function_summary",
			ProjectionHook: "code_function_summary",
			ReadSurface:    "none",
			PayloadSchema:  "github.com/eshu-hq/eshu-sdk/factschema/schema/code_function_source.v1.schema.json",
		},
		{
			Kind:           "code_function_summary",
			ReducerDomain:  "code_function_summary",
			ProjectionHook: "code_function_summary",
			ReadSurface:    "none",
			PayloadSchema:  "github.com/eshu-hq/eshu-sdk/factschema/schema/code_function_summary.v1.schema.json",
		},
		{
			Kind:           "code_interproc_evidence",
			ReducerDomain:  "code_interproc_evidence",
			ProjectionHook: "code_interproc_evidence",
			PayloadSchema:  "github.com/eshu-hq/eshu-sdk/factschema/schema/code_interproc_evidence.v1.schema.json",
		},
		{
			Kind:          "code_taint_evidence",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/code_taint_evidence.v1.schema.json",
		},
	},
	Producers: []contract.Producer{
		{
			ID:            "collector-git",
			Repository:    "eshu-hq/eshu-collector-git",
			Path:          ".",
			AuthorityMode: contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"code_dataflow_function",
				"code_dataflow_scanned",
				"code_function_source",
				"code_function_summary",
				"code_interproc_evidence",
				"code_taint_evidence",
			},
		},
	},
})
