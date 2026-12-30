// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/tfstate"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
)

func TestTerraformStateMatchNormalizationAndFailClosedContracts(t *testing.T) {
	t.Parallel()

	t.Run("normalizes addresses, preserves data prefix, and fails closed on count != 1", func(t *testing.T) {
		t.Parallel()

		var captured []tfstate.TerraformStateConfigMatchQuery
		resolver := &capturingConfigMatchResolver{
			counts: map[string]int{
				"uid-root":         1,
				"uid-mod-indexed":  1,
				"uid-ext-registry": 0,
				"uid-data":         0,
				"uid-collision":    2,
			},
			onCount: func(queries []tfstate.TerraformStateConfigMatchQuery) {
				captured = append([]tfstate.TerraformStateConfigMatchQuery(nil), queries...)
			},
		}

		rows := []canonical.TerraformStateResourceRow{
			{UID: "uid-root", Address: "aws_vpc.main", OwningRepoID: "repo-mono"},
			{UID: "uid-mod-indexed", Address: `module.env["prod.us"].module.vpc.aws_subnet.private[index:1]`, OwningRepoID: "repo-mono"},
			{UID: "uid-ext-registry", Address: "module.eks.aws_iam_role.this[0]", OwningRepoID: "repo-mono"},
			{UID: "uid-data", Address: "data.aws_ami.ubuntu", OwningRepoID: "repo-mono"},
			{UID: "uid-collision", Address: "module.shared.aws_security_group.db", OwningRepoID: "repo-mono"},
			{UID: "uid-malformed", Address: "module.only_prefix", OwningRepoID: "repo-mono"},
		}

		enriched := tfstate.ResolveConfigMatchAmbiguity(context.Background(), rows, resolver)
		if len(captured) != 5 {
			t.Fatalf("captured queries = %d, want 5 (malformed fails closed locally)", len(captured))
		}
		wantQueryAddresses := map[string]string{
			"uid-root":         "aws_vpc.main",
			"uid-mod-indexed":  "aws_subnet.private",
			"uid-ext-registry": "aws_iam_role.this",
			"uid-data":         "data.aws_ami.ubuntu",
			"uid-collision":    "aws_security_group.db",
		}
		for _, q := range captured {
			if want, ok := wantQueryAddresses[q.UID]; !ok || q.Address != want {
				t.Fatalf("query for %q had address %q, want %q", q.UID, q.Address, want)
			}
		}

		if enriched[2].ConfigMatchAmbiguous || !enriched[2].ConfigMatchNoCandidate {
			t.Fatalf("external registry flags = (amb=%v, noCand=%v), want (false, true)", enriched[2].ConfigMatchAmbiguous, enriched[2].ConfigMatchNoCandidate)
		}
		if enriched[3].ConfigMatchAmbiguous || !enriched[3].ConfigMatchNoCandidate {
			t.Fatalf("data source flags = (amb=%v, noCand=%v), want (false, true)", enriched[3].ConfigMatchAmbiguous, enriched[3].ConfigMatchNoCandidate)
		}
		if !enriched[4].ConfigMatchAmbiguous {
			t.Fatalf("collision ConfigMatchAmbiguous = false, want true")
		}
		if !enriched[5].ConfigMatchNoCandidate {
			t.Fatalf("malformed ConfigMatchNoCandidate = false, want true")
		}

		stmts := tfstate.BuildMatchesConfigEdgeStatements(canonical.CanonicalMaterialization{
			ScopeID:                 "scope-1",
			GenerationID:            "gen-1",
			TerraformStateResources: enriched,
		}, 500)
		if len(stmts) != 1 {
			t.Fatalf("statement count = %d, want 1", len(stmts))
		}
		if !strings.Contains(stmts[0].Cypher, "e.resolution_method = row.resolution_method") {
			t.Fatalf("Cypher missing resolution_method SET: %s", stmts[0].Cypher)
		}
		emitted := stmts[0].Parameters["rows"].([]map[string]any)
		if len(emitted) != 2 {
			t.Fatalf("emitted MATCHES_STATE rows = %d, want 2: %#v", len(emitted), emitted)
		}
		byUID := map[string]map[string]any{}
		for _, r := range emitted {
			byUID[r["uid"].(string)] = r
		}
		if byUID["uid-root"]["address"] != "aws_vpc.main" ||
			byUID["uid-root"]["resolution_method"] != terraformstate.ResolutionMethodExactAddress {
			t.Fatalf("uid-root row = %#v, want exact_address aws_vpc.main", byUID["uid-root"])
		}
		if byUID["uid-mod-indexed"]["address"] != "aws_subnet.private" ||
			byUID["uid-mod-indexed"]["resolution_method"] != terraformstate.ResolutionMethodResolvedModuleAddress {
			t.Fatalf("uid-mod-indexed row = %#v, want resolved_module_address aws_subnet.private", byUID["uid-mod-indexed"])
		}
	})

	t.Run("all malformed yields ConfigMatchNoCandidate and zero statements", func(t *testing.T) {
		t.Parallel()

		resolver := &fakeTerraformStateConfigMatchResolver{}
		enriched := tfstate.ResolveConfigMatchAmbiguity(context.Background(), []canonical.TerraformStateResourceRow{
			{UID: "uid-bad", Address: "module.vpc", OwningRepoID: "repo-mono"},
		}, resolver)
		if resolver.calls != 0 {
			t.Fatalf("resolver called %d times on malformed-only batch, want 0", resolver.calls)
		}
		if !enriched[0].ConfigMatchNoCandidate {
			t.Fatalf("ConfigMatchNoCandidate = false, want true")
		}
		stmts := tfstate.BuildMatchesConfigEdgeStatements(canonical.CanonicalMaterialization{
			ScopeID:                 "scope-1",
			GenerationID:            "gen-1",
			TerraformStateResources: enriched,
		}, 500)
		if len(stmts) != 0 {
			t.Fatalf("statements = %d, want 0", len(stmts))
		}
	})
}

type capturingConfigMatchResolver struct {
	counts  map[string]int
	onCount func([]tfstate.TerraformStateConfigMatchQuery)
}

func (r *capturingConfigMatchResolver) CountConfigMatchCandidates(
	_ context.Context,
	queries []tfstate.TerraformStateConfigMatchQuery,
) (map[string]int, error) {
	if r.onCount != nil {
		r.onCount(queries)
	}
	out := make(map[string]int, len(queries))
	for _, q := range queries {
		if count, ok := r.counts[q.UID]; ok {
			out[q.UID] = count
		}
	}
	return out, nil
}
