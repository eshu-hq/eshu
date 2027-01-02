// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package summary

import (
	"slices"
	"testing"

	factscode "github.com/eshu-hq/eshu/go/internal/facts/code"
)

var _ *Handler

func TestCodeDataflowHandlerBinding(t *testing.T) {
	t.Parallel()

	got := CodeDataflowHandlerBinding
	if want := "summary/handler_code_dataflow"; got.ID != want {
		t.Errorf("ID = %q, want %q", got.ID, want)
	}
	if want := "code_dataflow"; got.FamilyID != want {
		t.Errorf("FamilyID = %q, want %q", got.FamilyID, want)
	}
	if want := "go/internal/reducer/code/function/summary"; got.ReducerDir != want {
		t.Errorf("ReducerDir = %q, want %q", got.ReducerDir, want)
	}
	if want := "Handler"; got.Symbol != want {
		t.Errorf("Symbol = %q, want %q", got.Symbol, want)
	}
	wantKinds := []string{factscode.FunctionSourceFactKind, factscode.FunctionSummaryFactKind}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("Kinds = %v, want %v", got.Kinds, wantKinds)
	}
}
