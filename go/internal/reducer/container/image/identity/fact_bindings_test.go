// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"slices"
	"testing"
)

var _ = ContainerImageIdentityHandler.Handle

func TestCodeHandleBinding(t *testing.T) {
	t.Parallel()

	got := CodeHandleBinding
	if want := "identity/containerimage_handle_code"; got.ID != want {
		t.Errorf("ID = %q, want %q", got.ID, want)
	}
	if want := "code"; got.FamilyID != want {
		t.Errorf("FamilyID = %q, want %q", got.FamilyID, want)
	}
	if want := "go/internal/reducer/container/image/identity"; got.ReducerDir != want {
		t.Errorf("ReducerDir = %q, want %q", got.ReducerDir, want)
	}
	if want := "Handle"; got.Symbol != want {
		t.Errorf("Symbol = %q, want %q", got.Symbol, want)
	}
	wantKinds := []string{"content_entity"}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("Kinds = %v, want %v", got.Kinds, wantKinds)
	}
}
