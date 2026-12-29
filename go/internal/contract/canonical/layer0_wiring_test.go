// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"strings"
	"testing"
)

func TestLayer0CanonicalKeysContract(t *testing.T) {
	if MaxIndexedKeyBytes <= 0 {
		t.Fatalf("MaxIndexedKeyBytes must be positive, got %d", MaxIndexedKeyBytes)
	}
	if IndexValuePrefixBytes <= 0 || IndexValuePrefixBytes >= MaxIndexedKeyBytes {
		t.Fatalf("IndexValuePrefixBytes must be in (0, MaxIndexedKeyBytes), got %d", IndexValuePrefixBytes)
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
