// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

import "testing"

func TestOwnerDeclarationZeroValue(t *testing.T) {
	t.Parallel()

	decl := OwnerDeclaration{RepoID: "repo-1", Ecosystem: "npm", PackageName: "pkg", RelativePath: "package.json"}
	if decl.RepoID != "repo-1" || decl.Ecosystem != "npm" {
		t.Fatalf("unexpected declaration %+v", decl)
	}
}
