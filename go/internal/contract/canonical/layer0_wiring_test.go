// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"strings"
	"testing"
)

func TestLayer0CanonicalKeysContract(t *testing.T) {
	if MaxIndexedKeyBytes != 8000 {
		t.Fatalf("MaxIndexedKeyBytes = %d, want 8000", MaxIndexedKeyBytes)
	}
	if IndexValuePrefixBytes != 64 {
		t.Fatalf("IndexValuePrefixBytes = %d, want 64", IndexValuePrefixBytes)
	}
	if got := ModuleImportKey("pkg", "go"); got != "pkg@go" {
		t.Fatalf("ModuleImportKey = %q, want %q", got, "pkg@go")
	}
	prefix := IndexValuePrefix(strings.Repeat("a", IndexValuePrefixBytes+10))
	if len(prefix) != IndexValuePrefixBytes {
		t.Fatalf("IndexValuePrefix length = %d, want %d", len(prefix), IndexValuePrefixBytes)
	}
	empty := CanonicalMaterialization{}
	if !empty.IsEmpty() {
		t.Fatalf("zero materialization must report IsEmpty")
	}
	withRepo := CanonicalMaterialization{Repository: &RepositoryRow{RepoID: "r1"}}
	if withRepo.IsEmpty() {
		t.Fatalf("materialization with repository must not report IsEmpty")
	}
}
