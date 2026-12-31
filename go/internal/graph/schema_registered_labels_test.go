// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

func TestIsRegisteredLabelCoversAllSchemaLabels(t *testing.T) {
	t.Parallel()

	registered := RegisteredLabels()
	if !slices.IsSorted(registered) || len(slices.Compact(slices.Clone(registered))) != len(registered) {
		t.Fatalf("RegisteredLabels() must be sorted and unique, got len=%d", len(registered))
	}

	// Verify exact derivation against uidConstraintLabels, schemaConstraints,
	// and neo4jUIDLookupIndexes.
	wantSet := make(map[string]struct{}, len(uidConstraintLabels)+len(schemaConstraints)+len(neo4jUIDLookupIndexes))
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
	for _, stmt := range neo4jUIDLookupIndexes {
		if !strings.HasPrefix(stmt, "CREATE INDEX ") {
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
	if len(registered) != 169 {
		t.Fatalf("len(RegisteredLabels()) = %d, want 169 (147 uidConstraintLabels + 21 non-UID schemaConstraints + 1 neo4jUIDLookupIndexes Rationale)", len(registered))
	}

	for _, label := range registered {
		if !IsRegisteredLabel(label) {
			t.Errorf("IsRegisteredLabel(%q) = false, want true", label)
		}
	}

	// Spot-check all 21 non-UID schemaConstraints labels plus neo4jUIDLookupIndexes Rationale.
	nonUIDLabels := []string{
		"AdvisoryGroup", "Attestation", "CIDeployment", "CIRun", "CloudAction",
		"CodeownerTeam", "Directory", "Ecosystem", "Endpoint", "Environment",
		"EvidenceArtifact", "Parameter", "Platform", "Rationale", "Repository",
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
		{label: "Rationale", want: []string{"uid"}},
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
		{label: "Rationale", want: [][]string{{"uid"}}},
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

// mergeNodeLabelPattern matches Cypher node MERGE clauses carrying one or more
// static labels (for example `MERGE (n:Rationale {uid: ...})` or multi-label
// `MERGE (p:Package:PackageRegistryPackage {uid: ...})`), skipping dynamic
// format-verb templates such as `MERGE (n:%s ...)`.
var mergeNodeLabelPattern = regexp.MustCompile(
	"(?i)\\bMERGE\\s*\\(\\s*(?:[A-Za-z_][A-Za-z0-9_]*\\s*)?((?::\\s*`?[A-Za-z_][A-Za-z0-9_]*`?\\s*)+)",
)

var mergeSingleLabelPattern = regexp.MustCompile(`:\s*` + "`?" + `([A-Za-z_][A-Za-z0-9_]*)` + "`?")

// TestProductionMergeNodeLabelsAreRegistered scans every production (non-test)
// Go file under go/internal/ for Cypher MERGE node labels and verifies that
// every statically named MERGE node label is registered in IsRegisteredLabel.
func TestProductionMergeNodeLabelsAreRegistered(t *testing.T) {
	t.Parallel()

	internalRoot := reporoot.Join(t, "go", "internal")

	type finding struct {
		label string
		file  string
	}
	var unregistered []finding
	seenLabels := make(map[string]struct{})

	fset := token.NewFileSet()
	walkErr := filepath.Walk(internalRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case "vendor", "testdata", ".git", "node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return nil
		}
		rel, _ := filepath.Rel(internalRoot, path)
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, uerr := strconv.Unquote(lit.Value)
			if uerr != nil {
				return true
			}
			for _, match := range mergeNodeLabelPattern.FindAllStringSubmatch(val, -1) {
				for _, lm := range mergeSingleLabelPattern.FindAllStringSubmatch(match[1], -1) {
					label := lm[1]
					seenLabels[label] = struct{}{}
					if !IsRegisteredLabel(label) {
						unregistered = append(unregistered, finding{label: label, file: rel})
					}
				}
			}
			return true
		})
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walking %q: %v", internalRoot, walkErr)
	}
	if len(seenLabels) < 50 {
		t.Fatalf("scanned only %d distinct production MERGE node labels, want >= 50 (check path or regex)", len(seenLabels))
	}

	if len(unregistered) > 0 {
		sort.Slice(unregistered, func(i, j int) bool {
			if unregistered[i].label != unregistered[j].label {
				return unregistered[i].label < unregistered[j].label
			}
			return unregistered[i].file < unregistered[j].file
		})
		for _, u := range unregistered {
			t.Errorf("unregistered production MERGE node label %q in go/internal/%s: register it in internal/graph schema tables", u.label, u.file)
		}
		t.Fatalf("%d unregistered production MERGE node label(s) found", len(unregistered))
	}
}
