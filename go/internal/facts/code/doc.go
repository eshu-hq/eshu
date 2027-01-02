// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package code declares the fact-kind constants for parser-emitted
// code-intelligence evidence: the value-flow scan marker and per-function
// dataflow record, the function-level taint source and summary facts the
// collector emits from the parser's dataflow buckets, and the resolved
// intraprocedural and interprocedural taint findings the collector emits
// for reducer graph projection.
//
// It moved out of go/internal/facts (issue #6776). Every exported
// identifier was destuttered per docs/internal/naming.md rule 4: the
// former CodeTaintEvidenceFactKind is now TaintEvidenceFactKind,
// CodeInterprocEvidenceFactKind is now InterprocEvidenceFactKind,
// CodeFunctionSourceFactKind is now FunctionSourceFactKind, and
// CodeFunctionSummaryFactKind is now FunctionSummaryFactKind.
// DataflowScannedFactKind and DataflowFunctionFactKind kept their names —
// they never stuttered. The pre-move facts.Code* spellings no longer
// resolve: the facts root's transitional compat_code.go, which forwarded
// all seven of them (including the CodeFlowReadFactKinds function) to
// these destuttered names, was deleted in #6950 once the last caller
// moved off it. Callers use the code.<Name> spelling directly.
//
// Every kind here is enrolled in the facts root's schema-version admission
// regime (`code_dataflow` family in specs/fact-kind-registry.v1.yaml, schema
// version 1.0.0, wired into go/internal/facts/schema_version.go via
// DataflowFactKinds and DataflowSchemaVersion), matching the schema versions
// emitted by eshu-collector-git (`gitsatellite/contract.go`) and backed by
// checked-in JSON Schemas in github.com/eshu-hq/eshu-sdk/factschema.
//
// FlowReadFactKinds() is the one cross-cutting accessor: it returns the
// ordered subset (TaintEvidenceFactKind, InterprocEvidenceFactKind,
// DataflowFunctionFactKind) that must stay in lockstep with the SQL
// literal in codemodel.ListActiveCodeFlowFactsSQL
// (go/internal/query/codemodel/code_flow_postgres.go) and the
// fact_records_code_flow_repo_idx partial index predicate. Adding a kind
// to this function without updating both SQL sites leaves the index
// silently short of a kind the read still queries.
//
// This is a leaf declaration package: string constants, schema-version
// accessors, contract.Declare metadata, and the flow-read ordering accessor;
// no I/O, no collector or reducer logic.
package code
