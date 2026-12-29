// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scanner

import (
	"reflect"
	"testing"
)

var (
	_ = GoReachabilityScopeID
	_ = ParseGoReachabilityScopeID
	_ = ValidCloneURL
	_ = ResolveGoReachabilityTarget
	_ = GoModulePageWindow
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "GoReachabilityTarget", want: reflect.TypeOf((*GoReachabilityTarget)(nil)).Elem()},
		{name: "RequestedScopeSet", want: reflect.TypeOf((*RequestedScopeSet)(nil)).Elem()},
		{name: "GoModuleRepository", want: reflect.TypeOf((*GoModuleRepository)(nil)).Elem()},
		{name: "StaleEvidenceFence", want: reflect.TypeOf((*StaleEvidenceFence)(nil)).Elem()},
		{name: "StaleEvidenceFenceResult", want: reflect.TypeOf((*StaleEvidenceFenceResult)(nil)).Elem()},
		{name: "GoModuleRepositoryFilter", want: reflect.TypeOf((*GoModuleRepositoryFilter)(nil)).Elem()},
		{name: "GoModuleRepositoryPage", want: reflect.TypeOf((*GoModuleRepositoryPage)(nil)).Elem()},
		{name: "TargetKind", want: reflect.TypeOf((*TargetKind)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		GoReachabilityScopePrefix,
		InstallationOwnerKeyPrefix,
		GoModulePageSize,
		EcosystemGo,
		TargetRepository,
		TargetImage,
		TargetArtifact,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}

func TestGoReachabilityScopeIDRoundTrip(t *testing.T) {
	repoID := "repository:r_0123abcd"
	scopeID, err := GoReachabilityScopeID(repoID)
	if err != nil {
		t.Fatalf("GoReachabilityScopeID(%q) error: %v", repoID, err)
	}
	parsed, ok := ParseGoReachabilityScopeID(scopeID)
	if !ok || parsed != repoID {
		t.Fatalf("ParseGoReachabilityScopeID(%q) = %q, %v; want %q, true", scopeID, parsed, ok, repoID)
	}
	if _, err := GoReachabilityScopeID("https://example.com/owner/repo"); err == nil {
		t.Fatal("URL repository id must be refused")
	}
	if _, ok := ParseGoReachabilityScopeID(repoID); ok {
		t.Fatal("bare repository id must not parse as a scope id")
	}
	if slot, count := GoModulePageWindow(-1, 0, 0); slot != 0 || count != 1 {
		t.Fatalf("GoModulePageWindow empty fleet = %d, %d; want 0, 1", slot, count)
	}
	if slot, count := GoModulePageWindow(5, 300, 256); slot != 1 || count != 2 {
		t.Fatalf("GoModulePageWindow(5, 300, 256) = %d, %d; want 1, 2", slot, count)
	}
}
