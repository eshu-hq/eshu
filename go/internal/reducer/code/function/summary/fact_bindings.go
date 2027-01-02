// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package summary

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeDataflowHandlerBinding declares this package's verified reducer
// consumption of code_function_summary and code_function_source facts (#13821).
// Build-time metadata only.
var CodeDataflowHandlerBinding = contract.Bind(contract.Binding{
	ID:         "summary/handler_code_dataflow",
	FamilyID:   "code_dataflow",
	ReducerDir: "go/internal/reducer/code/function/summary",
	Symbol:     "Handler",
	Kinds:      []string{"code_function_source", "code_function_summary"},
})
