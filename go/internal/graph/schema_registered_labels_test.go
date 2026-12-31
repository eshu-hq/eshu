// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"slices"
	"strings"
	"testing"
)

func TestIsRegisteredLabelCoversAllSchemaLabels(t *testing.T) {
	t.Parallel()

	registered := RegisteredLabels()
	if !slices.IsSorted(registered) || len(slices.Compact(slices.Clone(registered))) != len(registered) {
		t.Fatalf("RegisteredLabels() must be sorted and unique, got len=%d", len(registered))
	}

	// Verify exact derivation against uidConstraintLabels and schemaConstraints.
	wantSet := make(map[string]struct{}, len(uidConstraintLabels)+len(schemaConstraints))
	for _, label := range uidConstraintLabels {
		wantSet[label] = struct{}{}
	}
	for _, stmt := range schemaConstraints {
		if !strings.HasPrefix(stmt, "CREATE CONSTRAINT ") {
			continue
		}
		key, err := parseSchemaIndexKey(stmt)
		if err != nil {
			t.Fatalf("parseSchemaIndexKey(%q): %v", stmt, err)
		}
		wantSet[key.Label] = struct{}{}
	}

	want := sortedLabels(wantSet)
	if !slices.Equal(registered, want) {
		t.Fatalf("RegisteredLabels() count=%d, want %d", len(registered), len(want))
	}
	if len(registered) != 168 {
		t.Fatalf("len(RegisteredLabels()) = %d, want 168 (147 uidConstraintLabels + 21 non-UID schemaConstraints labels)", len(registered))
	}

	for _, label := range registered {
		if !IsRegisteredLabel(label) {
			t.Errorf("IsRegisteredLabel(%q) = false, want true", label)
		}
	}

	// Spot-check all 21 non-UID labels and representative UID labels.
	nonUIDLabels := []string{
		"AdvisoryGroup", "Attestation", "CIDeployment", "CIRun", "CloudAction",
		"CodeownerTeam", "Directory", "Ecosystem", "Endpoint", "Environment",
		"EvidenceArtifact", "Parameter", "Platform", "Repository",
		"RuntimeDeclaration", "SBOMDocument", "SecurityAlert",
		"SourceLocalRecord", "Tier", "Workload", "WorkloadInstance",
	}
	for _, label := range nonUIDLabels {
		if !IsRegisteredLabel(label) {
			t.Errorf("non-UID label %q: IsRegisteredLabel = false, want true", label)
		}
		if HasUIDUniquenessConstraint(label) {
			t.Errorf("non-UID label %q unexpectedly has UID constraint", label)
		}
	}

	// Unregistered, empty, wrong-case, and injection strings must fail closed.
	for _, invalid := range []string{"", "cloudresource", "repository", "UnknownLabel", "CloudResource` DETACH DELETE n //"} {
		if IsRegisteredLabel(invalid) {
			t.Errorf("IsRegisteredLabel(%q) = true, want false", invalid)
		}
	}

	// Defensive copy check on RegisteredLabels.
	registered[0] = "Mutated"
	if RegisteredLabels()[0] == "Mutated" {
		t.Fatal("RegisteredLabels() exposed backing slice to caller mutation")
	}
}

func TestIdentityKeysForLabel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		label string
		want  []string
	}{
		{label: "CloudResource", want: []string{"uid"}},
		{label: "ExternalPrincipal", want: []string{"uid"}},
		{label: "Repository", want: []string{"id", "path"}},
		{label: "Workload", want: []string{"id"}},
		{label: "WorkloadInstance", want: []string{"id"}},
		{label: "Directory", want: []string{"path"}},
		{label: "Environment", want: []string{"name"}},
		{label: "CodeownerTeam", want: []string{"ref"}},
		{label: "File", want: []string{"path", "uid"}},
		{label: "Module", want: []string{"import_key", "uid"}},
		{label: "Function", want: []string{"line_number", "name", "path", "uid"}},
		{label: "Parameter", want: []string{"function_line_number", "name", "path"}},
		{label: "SourceLocalRecord", want: []string{"generation_id", "record_id", "scope_id"}},
		{label: "RuntimeDeclaration", want: []string{"line_number", "order_index", "relative_path", "repo_id", "runtime"}},
	}

	for _, tc := range cases {
		got, ok := IdentityKeysForLabel(tc.label)
		if !ok {
			t.Fatalf("IdentityKeysForLabel(%q) ok = false, want true", tc.label)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("IdentityKeysForLabel(%q) = %v, want %v", tc.label, got, tc.want)
		}
	}

	// Every registered label must have a non-empty, sorted union of identity keys.
	for _, label := range RegisteredLabels() {
		keys, ok := IdentityKeysForLabel(label)
		if !ok || len(keys) == 0 {
			t.Errorf("IdentityKeysForLabel(%q) = (%v, %v), want non-empty keys", label, keys, ok)
		}
		if !slices.IsSorted(keys) {
			t.Errorf("IdentityKeysForLabel(%q) = %v, want sorted union", label, keys)
		}
	}

	// Unregistered labels return (nil, false).
	for _, invalid := range []string{"", "UnknownLabel", "cloudresource"} {
		keys, ok := IdentityKeysForLabel(invalid)
		if ok || keys != nil {
			t.Errorf("IdentityKeysForLabel(%q) = (%v, %v), want (nil, false)", invalid, keys, ok)
		}
	}

	// Defensive copy: mutating returned slice must not affect subsequent calls.
	keys, ok := IdentityKeysForLabel("Repository")
	if !ok || len(keys) < 2 {
		t.Fatalf("IdentityKeysForLabel(Repository) = (%v, %v), want >=2 keys", keys, ok)
	}
	keys[0] = "mutated_key"
	fresh, ok := IdentityKeysForLabel("Repository")
	if !ok || fresh[0] != "id" {
		t.Fatalf("IdentityKeysForLabel(Repository) after caller mutation = %v, want [id path]", fresh)
	}
}

func TestIdentityKeyGroupsForLabel(t *testing.T) {
	t.Parallel()

	cases := []struct {
		label string
		want  [][]string
	}{
		{label: "CloudResource", want: [][]string{{"uid"}}},
		{label: "ExternalPrincipal", want: [][]string{{"uid"}}},
		{label: "Repository", want: [][]string{{"id"}, {"path"}}},
		{label: "Workload", want: [][]string{{"id"}}},
		{label: "File", want: [][]string{{"uid"}, {"path"}}},
		{label: "Module", want: [][]string{{"uid"}, {"import_key"}}},
		{label: "Function", want: [][]string{{"uid"}, {"name", "path", "line_number"}}},
		{label: "Parameter", want: [][]string{{"name", "path", "function_line_number"}}},
		{label: "SourceLocalRecord", want: [][]string{{"scope_id", "generation_id", "record_id"}}},
		{label: "RuntimeDeclaration", want: [][]string{{"repo_id", "relative_path", "line_number", "runtime", "order_index"}}},
	}

	for _, tc := range cases {
		got, ok := IdentityKeyGroupsForLabel(tc.label)
		if !ok {
			t.Fatalf("IdentityKeyGroupsForLabel(%q) ok = false, want true", tc.label)
		}
		if len(got) != len(tc.want) {
			t.Fatalf("IdentityKeyGroupsForLabel(%q) = %v, want %v", tc.label, got, tc.want)
		}
		for i := range tc.want {
			if !slices.Equal(got[i], tc.want[i]) {
				t.Errorf("IdentityKeyGroupsForLabel(%q)[%d] = %v, want %v", tc.label, i, got[i], tc.want[i])
			}
		}
	}

	// Every registered label has at least one non-empty group, and the sorted
	// union across all groups equals IdentityKeysForLabel(label).
	for _, label := range RegisteredLabels() {
		groups, ok := IdentityKeyGroupsForLabel(label)
		if !ok || len(groups) == 0 {
			t.Errorf("IdentityKeyGroupsForLabel(%q) = (%v, %v), want non-empty groups", label, groups, ok)
			continue
		}
		var union []string
		for _, group := range groups {
			if len(group) == 0 {
				t.Errorf("IdentityKeyGroupsForLabel(%q) contains empty group", label)
			}
			for _, prop := range group {
				if !slices.Contains(union, prop) {
					union = append(union, prop)
				}
			}
		}
		slices.Sort(union)
		flat, _ := IdentityKeysForLabel(label)
		if !slices.Equal(union, flat) {
			t.Errorf("label %q: sorted union of groups %v != IdentityKeysForLabel %v", label, union, flat)
		}
	}

	// Unregistered labels return (nil, false).
	for _, invalid := range []string{"", "UnknownLabel", "cloudresource"} {
		groups, ok := IdentityKeyGroupsForLabel(invalid)
		if ok || groups != nil {
			t.Errorf("IdentityKeyGroupsForLabel(%q) = (%v, %v), want (nil, false)", invalid, groups, ok)
		}
	}

	// Defensive copy on both inner and outer slices.
	groups, ok := IdentityKeyGroupsForLabel("Function")
	if !ok || len(groups) != 2 {
		t.Fatalf("IdentityKeyGroupsForLabel(Function) = (%v, %v), want 2 groups", groups, ok)
	}
	groups[1][0] = "mutated_prop"
	groups[0] = []string{"mutated_group"}
	fresh, ok := IdentityKeyGroupsForLabel("Function")
	if !ok || !slices.Equal(fresh[0], []string{"uid"}) || !slices.Equal(fresh[1], []string{"name", "path", "line_number"}) {
		t.Fatalf("IdentityKeyGroupsForLabel(Function) after caller mutation = %v, want [[uid] [name path line_number]]", fresh)
	}
}
