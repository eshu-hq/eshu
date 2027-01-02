// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import (
	"slices"
	"testing"
)

var _ = Handler.Handle

func TestCodeHandleBinding(t *testing.T) {
	t.Parallel()

	got := CodeHandleBinding
	if want := "semantic/handle"; got.ID != want {
		t.Errorf("ID = %q, want %q", got.ID, want)
	}
	if want := "code"; got.FamilyID != want {
		t.Errorf("FamilyID = %q, want %q", got.FamilyID, want)
	}
	if want := "go/internal/reducer/code/semantic"; got.ReducerDir != want {
		t.Errorf("ReducerDir = %q, want %q", got.ReducerDir, want)
	}
	if want := "Handle"; got.Symbol != want {
		t.Errorf("Symbol = %q, want %q", got.Symbol, want)
	}
	wantKinds := []string{"content_entity", "repository"}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("Kinds = %v, want %v", got.Kinds, wantKinds)
	}
}
