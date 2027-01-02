// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package taint

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeDataflowEvidenceBinding declares this package's verified reducer
// consumption of code_taint_evidence facts (#13821). Build-time metadata only.
var CodeDataflowEvidenceBinding = contract.Bind(contract.Binding{
	ID:         "taint/evidence_handler_code_dataflow",
	FamilyID:   "code_dataflow",
	ReducerDir: "go/internal/reducer/code/taint",
	Symbol:     "EvidenceHandler",
	Kinds:      []string{"code_taint_evidence"},
})

// CodeDataflowInterprocEvidenceBinding declares this package's verified reducer
// consumption of code_interproc_evidence facts (#13821). Build-time metadata only.
var CodeDataflowInterprocEvidenceBinding = contract.Bind(contract.Binding{
	ID:         "taint/interproc_evidence_handler_code_dataflow",
	FamilyID:   "code_dataflow",
	ReducerDir: "go/internal/reducer/code/taint",
	Symbol:     "InterprocEvidenceHandler",
	Kinds:      []string{"code_interproc_evidence"},
})
