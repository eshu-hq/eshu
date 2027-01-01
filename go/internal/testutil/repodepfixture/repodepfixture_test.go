// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repodepfixture

import "testing"

func TestConcurrencyFactsAndEvidence(t *testing.T) {
	t.Parallel()

	envelopes := ConcurrencyFacts()
	catalog := RepositoryCatalog(envelopes)
	if got, want := len(catalog), 11; got != want {
		t.Fatalf("len(RepositoryCatalog) = %d, want %d", got, want)
	}
	evidence := DiscoveredEvidence(envelopes)
	if got, want := len(evidence), 8; got != want {
		t.Fatalf("len(DiscoveredEvidence) = %d, want %d", got, want)
	}
}

func TestBackfillProofFactsPreservesDualArmAndCardinalities(t *testing.T) {
	t.Parallel()

	envelopes := BackfillProofFacts()
	dualArm := 0
	for _, env := range envelopes {
		if _, ok := env.Payload["linked_repo_id"]; ok {
			dualArm++
		}
	}
	if dualArm != 1 {
		t.Fatalf("dual-arm facts = %d, want 1", dualArm)
	}
	if got, want := len(DiscoveredEvidence(envelopes)), 8; got != want {
		t.Fatalf("len(DiscoveredEvidence(BackfillProofFacts)) = %d, want %d", got, want)
	}
}

func TestContentFactCarriesStructuredTerraformRepoReferences(t *testing.T) {
	t.Parallel()

	contentFacts := 0
	for _, env := range ConcurrencyFacts() {
		if env.FactKind != contentFactKind {
			continue
		}
		contentFacts++
		parsed, ok := env.Payload["parsed_file_data"].(map[string]any)
		if !ok {
			t.Fatalf("content fact %s parsed_file_data = %#v, want object", env.StableFactKey, env.Payload["parsed_file_data"])
		}
		refs, ok := parsed["terraform_repo_references"].([]any)
		if !ok || len(refs) == 0 {
			t.Fatalf("content fact %s parsed_file_data.terraform_repo_references = %#v, want non-empty bucket", env.StableFactKey, parsed["terraform_repo_references"])
		}
		row, ok := refs[0].(map[string]any)
		if !ok {
			t.Fatalf("content fact %s terraform_repo_references[0] = %#v, want object", env.StableFactKey, refs[0])
		}
		if row["ref_kind"] != "app_repo" {
			t.Fatalf("content fact %s terraform_repo_references[0].ref_kind = %#v, want app_repo", env.StableFactKey, row["ref_kind"])
		}
		if row["name"] == "" || row["value"] == "" {
			t.Fatalf("content fact %s terraform_repo_references[0] missing name/value: %#v", env.StableFactKey, row)
		}
	}
	if contentFacts == 0 {
		t.Fatal("ConcurrencyFacts emitted no content facts")
	}
}
