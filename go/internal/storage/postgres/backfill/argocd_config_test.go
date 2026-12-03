// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestLoadArgoCDGeneratorConfigFactsPassesRepoIDsAndScans(t *testing.T) {
	t.Parallel()

	payload := `{"repo_id":"repo:gitops-config","content_path":"apps/payments/config.yaml","content_body":"service: payments-api"}`
	queryer := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{contentFactRow("cfg-1", "scope-cfg", "gen-cfg", "content", payload)}},
		},
	}

	loaded, err := LoadArgoCDGeneratorConfigFacts(
		context.Background(),
		queryer,
		[]string{"repo:gitops-config"},
	)
	if err != nil {
		t.Fatalf("LoadArgoCDGeneratorConfigFacts returned error: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded %d facts, want 1", len(loaded))
	}
	if loaded[0].FactKind != "content" {
		t.Fatalf("loaded fact kind = %q, want content", loaded[0].FactKind)
	}

	if len(queryer.queries) != 1 {
		t.Fatalf("issued %d queries, want 1", len(queryer.queries))
	}
	call := queryer.queries[0]
	if call.query != ListArgoCDGeneratorConfigFactRecordsFirstPageQuery {
		t.Fatalf("unexpected query:\n%s", call.query)
	}
	if len(call.args) != 2 {
		t.Fatalf("query args = %d, want 2 (repo ids + LIMIT)", len(call.args))
	}
	repoArgs, ok := call.args[0].(array.StringArray)
	if !ok {
		t.Fatalf("query arg type = %T, want array.StringArray", call.args[0])
	}
	if len(repoArgs) != 1 || repoArgs[0] != "repo:gitops-config" {
		t.Fatalf("repo args = %v, want [repo:gitops-config]", []string(repoArgs))
	}
	if limit, ok := call.args[1].(int); !ok || limit != backfillFactPageSize {
		t.Fatalf("LIMIT arg = %#v, want %d", call.args[1], backfillFactPageSize)
	}
}

func TestLoadArgoCDGeneratorConfigFactsEmptyReposShortCircuits(t *testing.T) {
	t.Parallel()

	queryer := &fakeExecQueryer{}
	loaded, err := LoadArgoCDGeneratorConfigFacts(context.Background(), queryer, nil)
	if err != nil {
		t.Fatalf("expected nil error for empty repos, got %v", err)
	}
	if loaded != nil {
		t.Fatalf("expected nil facts for empty repos, got %v", loaded)
	}
	if len(queryer.queries) != 0 {
		t.Fatalf("expected no queries for empty repos, got %d", len(queryer.queries))
	}
}

func TestArgoCDGeneratorConfigQueryShape(t *testing.T) {
	t.Parallel()

	query := ListArgoCDGeneratorConfigFactRecordsQuery
	for _, want := range []string{
		"VALUES ('content'::text), ('file'::text)",
		"fact.fact_kind = latest.fact_kind",
		"payload->>'repo_id'",
		"= ANY($1)",
		"candidate_scopes",
		"config_repo_generations AS MATERIALIZED",
		"JOIN LATERAL (",
		".yaml",
		".yml",
		".json",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("argocd config query missing %q", want)
		}
	}
}

func TestArgoCDGeneratorConfigQueryBoundsLatestGenerationsToConfigRepos(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"base":   ListArgoCDGeneratorConfigFactRecordsQuery,
		"first":  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"cursor": ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	} {
		const (
			cteStartMarker = "WITH candidate_scopes AS ("
			cteEndMarker   = "FROM config_repo_generations AS latest"
		)
		startIdx := strings.Index(query, cteStartMarker)
		endIdx := strings.Index(query, cteEndMarker)
		if startIdx < 0 || endIdx <= startIdx {
			t.Fatalf("argocd config %s query missing candidate_scopes/config_repo_generations CTE boundaries:\n%s", name, query)
		}
		cteBody := query[startIdx:endIdx]
		for _, want := range []string{
			"'" + scope.GitRepositoryScopePrefix + "' || target.repo_id",
			"scope.scope_id NOT LIKE '" + scope.GitRepositoryScopePrefix + "%'",
			"(scope.scope_kind IN ('" + string(scope.KindRepository) + "', '') OR scope.scope_kind IS NULL)",
			"config_repo_generations AS MATERIALIZED (",
			"JOIN LATERAL (",
			"CROSS JOIN (VALUES ('content'::text), ('file'::text)) AS kinds(fact_kind)",
		} {
			if !strings.Contains(cteBody, want) {
				t.Fatalf("argocd config %s CTE missing %q:\n%s", name, want, cteBody)
			}
		}
		for _, forbid := range []string{
			"fact_records",
			"LEFT JOIN ingestion_scopes",
			"DISTINCT ON (generation.scope_id)",
			"scope.scope_kind NOT IN",
			"'" + string(scope.KindAccount) + "'",
		} {
			if strings.Contains(cteBody, forbid) {
				t.Fatalf("argocd config %s CTE must not contain %q:\n%s", name, forbid, cteBody)
			}
		}
	}
}

func TestMergeRelationshipFactsDedupesByFactID(t *testing.T) {
	t.Parallel()

	primary := []facts.Envelope{
		{FactID: "fact-a"},
		{FactID: "fact-b"},
	}
	secondary := []facts.Envelope{
		{FactID: "fact-b"}, // duplicate already present in primary
		{FactID: "fact-c"},
	}

	merged := MergeRelationshipFacts(primary, secondary)
	ids := make([]string, 0, len(merged))
	for _, envelope := range merged {
		ids = append(ids, envelope.FactID)
	}
	if got, want := strings.Join(ids, ","), "fact-a,fact-b,fact-c"; got != want {
		t.Fatalf("merged fact IDs = %q, want %q", got, want)
	}
}

func TestMergeRelationshipFactsEmptySecondaryReturnsPrimary(t *testing.T) {
	t.Parallel()

	primary := []facts.Envelope{{FactID: "fact-a"}}
	merged := MergeRelationshipFacts(primary, nil)
	if len(merged) != 1 || merged[0].FactID != "fact-a" {
		t.Fatalf("merged = %v, want [fact-a]", merged)
	}
}
