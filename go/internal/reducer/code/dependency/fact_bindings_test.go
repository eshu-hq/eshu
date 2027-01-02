// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dependency

import (
	"slices"
	"testing"
)

var _ = BuildCodeImportRepoDependencyIntents

func TestCodeBuildCodeImportRepoDependencyIntentsBinding(t *testing.T) {
	t.Parallel()

	got := CodeBuildCodeImportRepoDependencyIntentsBinding
	if want := "dependency/reducer_build_code_import_repo_intents"; got.ID != want {
		t.Errorf("ID = %q, want %q", got.ID, want)
	}
	if want := "code"; got.FamilyID != want {
		t.Errorf("FamilyID = %q, want %q", got.FamilyID, want)
	}
	if want := "go/internal/reducer/code/dependency"; got.ReducerDir != want {
		t.Errorf("ReducerDir = %q, want %q", got.ReducerDir, want)
	}
	if want := "BuildCodeImportRepoDependencyIntents"; got.Symbol != want {
		t.Errorf("Symbol = %q, want %q", got.Symbol, want)
	}
	wantKinds := []string{"content_entity", "file", "repository"}
	if !slices.Equal(got.Kinds, wantKinds) {
		t.Errorf("Kinds = %v, want %v", got.Kinds, wantKinds)
	}
}
