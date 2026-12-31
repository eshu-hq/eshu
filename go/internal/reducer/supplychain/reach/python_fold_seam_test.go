// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"context"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// snapshotPythonFolder is a store stand-in whose method carries the same
// signature as the Postgres implementation: the fold travels as the Layer 0
// contractsupply.FileFoldSnapshot, not as a *FileReachabilityFold.
type snapshotPythonFolder struct {
	got contractsupply.FileFoldSnapshot
}

func (s *snapshotPythonFolder) FoldPythonReachabilityFiles(
	_ context.Context,
	_, _, _ string,
	_ []string,
	fold contractsupply.FileFoldSnapshot,
) (int, int64, error) {
	s.got = fold
	return 0, 0, nil
}

// TestPythonReachabilityFileFolderTakesTheContractSnapshot pins the seam the
// evidence loader's run-time type assertion depends on. Go satisfies an
// interface by identical method signature, so a store whose method takes
// contractsupply.FileFoldSnapshot satisfies the interface only if the
// interface says the same; a drifted signature compiles but makes the
// assertion fail silently and turns off scope-file delegation (#13722). The
// real store is pinned in storage/postgres/supply/winners.
func TestPythonReachabilityFileFolderTakesTheContractSnapshot(t *testing.T) {
	t.Parallel()

	var store any = &snapshotPythonFolder{}
	folder, ok := store.(PythonReachabilityFileFolder)
	if !ok {
		t.Fatal("a store method taking contractsupply.FileFoldSnapshot no longer satisfies PythonReachabilityFileFolder")
	}

	fold := NewFileReachabilityFold(nil)
	if _, _, err := folder.FoldPythonReachabilityFiles(t.Context(), "scope", "generation", "key", nil, fold); err != nil {
		t.Fatalf("FoldPythonReachabilityFiles() error = %v", err)
	}
	if got := store.(*snapshotPythonFolder).got; got != contractsupply.FileFoldSnapshot(fold) {
		t.Fatalf("store received %v, want the caller's fold passed through unchanged", got)
	}
}
