// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
)

const remoteStateTestKey = "stack-a/terraform.tfstate"

func remoteStateReaderRow(repoID, bucket string, bucketLiteral bool) []any {
	literal := "false"
	if bucketLiteral {
		literal = "true"
	}
	return []any{
		repoID, "git:" + repoID, "gen-" + repoID, "data.tf",
		[]byte(`[{"data_type":"terraform_remote_state","data_name":"stack_a","backend":"s3",
			"remote_state_locator":{"bucket":"` + bucket + `","bucket_is_literal":` + literal + `,
			"key":"` + remoteStateTestKey + `","key_is_literal":true}}]`),
	}
}

func remoteStateOwnerRow(repoID string, context string) []any {
	return []any{
		repoID, "repository:" + repoID, "gen-" + repoID,
		time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC), "", []byte(context),
	}
}

const variableDefaultBucketOwner = `{
	"terraform_variables":[{"name":"state_bucket","default":"tfstate-prod","path":"variables.tf"}],
	"terraform_backends":[{"backend_kind":"s3","bucket":"var.state_bucket","bucket_is_literal":false,
		"key":"` + remoteStateTestKey + `","key_is_literal":true,"path":"backend.tf"}]
}`

func TestLoadTerraformRemoteStateIndexSkipsOwnerScanWithoutReads(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	index, err := PostgresTerraformBackendQuery{DB: db}.LoadTerraformRemoteStateIndex(context.Background())
	if err != nil {
		t.Fatalf("LoadTerraformRemoteStateIndex() error = %v", err)
	}
	if len(index.Reads) != 0 || len(index.Owners) != 0 {
		t.Fatalf("index = %+v, want empty", index)
	}
	if len(db.queries) != 1 {
		t.Fatalf("queries = %d, want only the reader query", len(db.queries))
	}
	for _, fragment := range []string{
		"active_generation_id",
		"generation.status = 'active'",
		`@> '[{"data_type": "terraform_remote_state"}]'`,
	} {
		if !strings.Contains(db.queries[0].query, fragment) {
			t.Fatalf("reader query missing %q: %s", fragment, db.queries[0].query)
		}
	}
}

func TestLoadTerraformRemoteStateIndexEvaluatesOwnerVariables(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{remoteStateReaderRow("repo-reader", "tfstate-prod", true)}},
		{rows: [][]any{remoteStateOwnerRow("repo-owner", variableDefaultBucketOwner)}},
	}}
	index, err := PostgresTerraformBackendQuery{DB: db}.LoadTerraformRemoteStateIndex(context.Background())
	if err != nil {
		t.Fatalf("LoadTerraformRemoteStateIndex() error = %v", err)
	}
	if len(index.Reads) != 1 || index.Reads[0].ReaderRepoID != "repo-reader" || index.Reads[0].FilePath != "data.tf" {
		t.Fatalf("reads = %+v, want one repo-reader read from data.tf", index.Reads)
	}
	// The observed partition rides with the read so a consumer can refuse
	// evidence for a reader generation that has since advanced (#12701).
	if got := index.Reads[0]; got.ReaderScopeID != "git:repo-reader" || got.ReaderGenerationID != "gen-repo-reader" {
		t.Fatalf("read partition = (%q, %q), want (git:repo-reader, gen-repo-reader)", got.ReaderScopeID, got.ReaderGenerationID)
	}

	got := relationships.ResolveTerraformRemoteStateEvidence(index, nil)
	if len(got.Evidence) != 1 {
		t.Fatalf("evidence = %#v, want one", got.Evidence)
	}
	if got.Evidence[0].TargetRepoID != "repo-owner" || got.Evidence[0].Details["resolution_mode"] != "exact_locator" {
		t.Fatalf("evidence = %#v, want an exact_locator link to repo-owner (owner bucket from its variable default)", got.Evidence[0])
	}
}

func TestLoadTerraformRemoteStateIndexKeepsEveryOwnerForAmbiguity(t *testing.T) {
	t.Parallel()

	secondOwner := `[{"backend_kind":"s3","bucket":"tfstate-prod","bucket_is_literal":true,
		"key":"` + remoteStateTestKey + `","key_is_literal":true,"path":"backend.tf"}]`
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{remoteStateReaderRow("repo-reader", "${var.env}-tfstate", false)}},
		{rows: [][]any{
			remoteStateOwnerRow("repo-owner", variableDefaultBucketOwner),
			remoteStateOwnerRow("repo-other", secondOwner),
		}},
	}}
	index, err := PostgresTerraformBackendQuery{DB: db}.LoadTerraformRemoteStateIndex(context.Background())
	if err != nil {
		t.Fatalf("LoadTerraformRemoteStateIndex() error = %v", err)
	}
	got := relationships.ResolveTerraformRemoteStateEvidence(index, map[string]struct{}{"repo-owner": {}})
	if len(got.Evidence) != 0 || got.Reverse.Ambiguous != 1 {
		t.Fatalf("resolution = %+v, want no evidence and one ambiguous reverse read", got)
	}
}

func TestLoadTerraformRemoteStateIndexRequiresDB(t *testing.T) {
	t.Parallel()

	if _, err := (PostgresTerraformBackendQuery{}).LoadTerraformRemoteStateIndex(context.Background()); err == nil {
		t.Fatal("LoadTerraformRemoteStateIndex() error = nil, want a missing-database error")
	}
}

// TestRemoteStateReadersQueryMatchesIndexPredicate pins every partial
// predicate term of the terraform remote-state readers index into the
// reader query (with the fact. alias), so the planner can prove the
// index applies. Wave 2A: terms are derived from the v1 baseline dump
// form (casts stripped, case-insensitive match).
func TestRemoteStateReadersQueryMatchesIndexPredicate(t *testing.T) {
	t.Parallel()

	baseline := baselineSQLForTest()
	nameAt := strings.Index(baseline, "CREATE INDEX IF NOT EXISTS fact_records_terraform_remote_state_readers_idx")
	if nameAt < 0 {
		t.Fatal("baseline has no remote-state readers index")
	}
	stmt := baseline[nameAt:]
	whereAt := strings.Index(stmt, "WHERE ")
	semiAt := strings.Index(stmt, ";")
	if whereAt < 0 || semiAt < 0 {
		t.Fatal("baseline readers index has no WHERE clause")
	}
	clause := strings.ReplaceAll(strings.TrimSpace(stmt[whereAt+len("WHERE "):semiAt]), "::text", "")
	parts := strings.Split(clause, ") AND (")
	if len(parts) != 4 {
		t.Fatalf("index predicate terms = %d (%v), want 4", len(parts), parts)
	}
	normalize := func(s string) string {
		s = strings.ToLower(s)
		s = strings.ReplaceAll(s, "::text", "")
		s = strings.ReplaceAll(s, "::jsonb", "")
		s = strings.Map(func(r rune) rune {
			if r == '(' || r == ')' || r == ' ' || r == '\t' || r == '\n' {
				return -1
			}
			return r
		}, s)
		return s
	}
	readerNorm := normalize(listActiveTerraformRemoteStateReadersQuery)
	for _, term := range parts {
		term = strings.TrimSpace(strings.Trim(term, "()"))
		aliased := strings.Replace(term, "payload ->", "fact.payload ->", 1)
		aliased = strings.Replace(aliased, "payload->", "fact.payload->", 1)
		if !strings.HasPrefix(aliased, "(") && !strings.HasPrefix(aliased, "fact.") {
			aliased = "fact." + aliased
		}
		if !strings.Contains(readerNorm, normalize(aliased)) {
			t.Fatalf("reader query missing index predicate term %q", aliased)
		}
	}
}
