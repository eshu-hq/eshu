// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inheritance

import (
	"slices"
	"testing"
)

var _ = ExtractRows

func TestCodeExtractRowsBinding(t *testing.T) {
	t.Parallel()

	got := CodeExtractRowsBinding
	if want := "inheritance/extract_rows_code"; got.ID != want {
		t.Errorf("ID = %q, want %q", got.ID, want)
	}
	if want := "code"; got.FamilyID != want {
		t.Errorf("FamilyID = %q, want %q", got.FamilyID, want)
	}
	if want := "go/internal/reducer/code/inheritance"; got.ReducerDir != want {
		t.Errorf("ReducerDir = %q, want %q", got.ReducerDir, want)
	}
	if want := "ExtractRows"; got.Symbol != want {
		t.Errorf("Symbol = %q, want %q", got.Symbol, want)
	}
	wantKinds := []string{"content_entity"}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("Kinds = %v, want %v", got.Kinds, wantKinds)
	}
}
