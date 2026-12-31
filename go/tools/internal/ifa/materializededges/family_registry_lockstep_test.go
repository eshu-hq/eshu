// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

// TestFamilyRegistryMatchesCoveredFamilies proves specs/ifa-family-registry.v1.yaml
// is 1:1 with the covered families in specs/ifa-materialized-edge-coverage*.v1.yaml,
// every registered family exists in reducer.MaterializedEdgeFamilies() U
// reducer.DirectMaterializedEdgeFamilies(), and every declared handler_go_file,
// citation, and secrets-IAM wiring path resolves on disk.
func TestFamilyRegistryMatchesCoveredFamilies(t *testing.T) {
	t.Parallel()

	repoRoot := repoRootDir(t)
	specsDir := filepath.Join(repoRoot, "specs")
	reg, err := ifa.LoadFamilyRegistry(filepath.Join(specsDir, ifa.FamilyRegistryFileName))
	if err != nil {
		t.Fatalf("LoadFamilyRegistry: %v", err)
	}
	if err := reg.ValidatePaths(repoRoot); err != nil {
		t.Fatalf("ValidatePaths: %v", err)
	}

	knownReducer := make(map[string]struct{})
	for _, f := range reducer.MaterializedEdgeFamilies() {
		knownReducer[f] = struct{}{}
	}
	for _, f := range reducer.DirectMaterializedEdgeFamilies() {
		knownReducer[f] = struct{}{}
	}
	for _, f := range reg.Names() {
		if _, ok := knownReducer[f]; !ok {
			t.Errorf("family %q in specs/%s is not returned by reducer.(Direct)MaterializedEdgeFamilies()", f, ifa.FamilyRegistryFileName)
		}
	}

	manifest, _, err := LoadMaterializedEdgeLedger(specsDir)
	if err != nil {
		t.Fatalf("LoadMaterializedEdgeLedger: %v", err)
	}
	coveredSet := make(map[string]struct{})
	for _, sc := range manifest.Coverage {
		if fam, ok := strings.CutPrefix(sc.Surface, MaterializedEdgeSurfacePrefix); ok {
			coveredSet[fam] = struct{}{}
		}
	}
	wantCovered := make([]string, 0, len(coveredSet))
	for f := range coveredSet {
		wantCovered = append(wantCovered, f)
	}
	sort.Strings(wantCovered)

	got := reg.Names()
	sort.Strings(got)
	if !slices.Equal(got, wantCovered) {
		t.Fatalf("specs/%s families mismatch covered materialized-edge ledger families:\n got (%d): %v\nwant (%d): %v",
			ifa.FamilyRegistryFileName, len(got), got, len(wantCovered), wantCovered)
	}

	const secretsWiring = "go/internal/app/reducer/handlers/secrets_iam_graph_wiring.go"
	for _, fam := range []string{
		"authenticates_vault_role",
		"uses_vault_policy",
		"grants_secret_read",
		"assumes_iam_role",
		"uses_service_account",
	} {
		entry, ok := reg.Family(fam)
		if !ok {
			t.Fatalf("missing secrets-IAM family %q in %s", fam, ifa.FamilyRegistryFileName)
		}
		if !slices.Contains(entry.Citations, secretsWiring) {
			t.Errorf("family %q missing live wiring citation %q", fam, secretsWiring)
		}
	}
}
