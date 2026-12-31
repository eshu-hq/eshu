// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type relationshipWriteResult struct {
	affected int64
	err      error
}

func (r relationshipWriteResult) LastInsertId() (int64, error) { return 0, nil }
func (r relationshipWriteResult) RowsAffected() (int64, error) { return r.affected, r.err }

type relationshipWriteExecutor struct {
	calls   []fake.ExecCall
	results []sql.Result
	err     error
}

func (e *relationshipWriteExecutor) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	idx := len(e.calls)
	e.calls = append(e.calls, fake.ExecCall{Query: query, Args: args})
	if e.err != nil {
		return nil, e.err
	}
	if idx < len(e.results) {
		return e.results[idx], nil
	}
	return relationshipWriteResult{affected: 1}, nil
}

func (*relationshipWriteExecutor) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("QueryContext not expected")
}

func TestRelationshipDigestAndCandidateID(t *testing.T) {
	t.Parallel()

	d1 := RelationshipDigest("cand", "gen-1", "", "src")
	d2 := RelationshipDigest("cand", "gen-1", "", "src")
	d3 := RelationshipDigest("cand", "gen-1", "x", "src")
	if d1 != d2 {
		t.Fatalf("RelationshipDigest not deterministic: %q vs %q", d1, d2)
	}
	if d1 == d3 {
		t.Fatalf("RelationshipDigest empty part collided with non-empty part: %q", d1)
	}
	if !strings.HasPrefix(d1, "cand_") || len(d1) != len("cand_")+16 {
		t.Fatalf("RelationshipDigest format = %q, want cand_<16 hex>", d1)
	}

	c := relationships.Candidate{
		SourceEntityID:   "ent:a",
		TargetEntityID:   "ent:b",
		RelationshipType: relationships.RelDeploysFrom,
	}
	id0 := RelationshipCandidateID("gen-1", 0, c)
	id1 := RelationshipCandidateID("gen-1", 1, c)
	if id0 == id1 {
		t.Fatalf("RelationshipCandidateID ignored ordinal: %q", id0)
	}
	if !strings.HasPrefix(id0, "candidate_") {
		t.Fatalf("RelationshipCandidateID prefix = %q, want candidate_", id0)
	}
}

func TestUpsertRelationshipCandidates(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	exec := &relationshipWriteExecutor{}
	if err := UpsertRelationshipCandidates(ctx, exec, "gen-1", nil); err != nil {
		t.Fatalf("empty candidates error = %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("empty candidates issued %d calls, want 0", len(exec.calls))
	}

	candidates := []relationships.Candidate{
		{
			SourceRepoID:     "repo:a",
			TargetRepoID:     "",
			SourceEntityID:   "ent:a",
			TargetEntityID:   "ent:b",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.9,
			EvidenceCount:    2,
			Rationale:        "matched",
			Details:          map[string]any{"k": "v"},
		},
	}
	if err := UpsertRelationshipCandidates(ctx, exec, "gen-1", candidates); err != nil {
		t.Fatalf("UpsertRelationshipCandidates() error = %v", err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(exec.calls))
	}
	if exec.calls[0].Query != InsertCandidateSQL {
		t.Fatalf("unexpected query: %s", exec.calls[0].Query)
	}
	if got := exec.calls[0].Args[0]; got != RelationshipCandidateID("gen-1", 0, candidates[0]) {
		t.Fatalf("candidate_id = %v, want %v", got, RelationshipCandidateID("gen-1", 0, candidates[0]))
	}
	if exec.calls[0].Args[2] != "repo:a" || exec.calls[0].Args[3] != nil {
		t.Fatalf("repo args = (%v, %v), want (repo:a, nil)", exec.calls[0].Args[2], exec.calls[0].Args[3])
	}

	// Marshal error
	bad := []relationships.Candidate{{Details: map[string]any{"bad": func() {}}}}
	if err := UpsertRelationshipCandidates(ctx, exec, "gen-1", bad); err == nil {
		t.Fatalf("marshal error = nil, want marshal candidate details")
	} else {
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Fatalf("marshal error = %v, want wrapped *json.UnsupportedTypeError", err)
		}
	}

	// Exec error
	boom := errors.New("boom")
	failExec := &relationshipWriteExecutor{err: boom}
	if err := UpsertRelationshipCandidates(ctx, failExec, "gen-1", candidates); !errors.Is(err, boom) {
		t.Fatalf("exec error = %v, want %v", err, boom)
	}
}

func TestUpsertResolvedRelationships(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	exec := &relationshipWriteExecutor{}
	got, err := UpsertResolvedRelationships(ctx, exec, "gen-1", nil)
	if err != nil {
		t.Fatalf("empty resolved error = %v", err)
	}
	if got.Inserted != 0 || len(got.RepoIDs) != 0 || len(exec.calls) != 0 {
		t.Fatalf("empty resolved = %+v calls=%d", got, len(exec.calls))
	}

	rows := []relationships.ResolvedRelationship{
		{
			SourceRepoID:     " repo:a ",
			TargetRepoID:     "repo:b",
			RelationshipType: relationships.RelDeploysFrom,
			Confidence:       0.95,
			EvidenceCount:    3,
			Rationale:        "r1",
			ResolutionSource: relationships.ResolutionSourceAssertion,
			Details:          map[string]any{"a": 1},
		},
		{
			SourceRepoID:     "repo:a",
			TargetRepoID:     "   ",
			RelationshipType: relationships.RelReadsConfigFrom,
			Confidence:       0.8,
			EvidenceCount:    1,
			Rationale:        "r2",
			ResolutionSource: relationships.ResolutionSourceAssertion,
		},
	}
	exec.results = []sql.Result{
		relationshipWriteResult{affected: 1},
		relationshipWriteResult{affected: 0},
	}
	got, err = UpsertResolvedRelationships(ctx, exec, "gen-1", rows)
	if err != nil {
		t.Fatalf("UpsertResolvedRelationships() error = %v", err)
	}
	if got.Inserted != 1 {
		t.Fatalf("Inserted = %d, want 1", got.Inserted)
	}
	if !slices.Equal(got.RepoIDs, []string{"repo:a", "repo:b"}) {
		t.Fatalf("RepoIDs = %v, want [repo:a repo:b]", got.RepoIDs)
	}
	if len(exec.calls) != 2 || exec.calls[0].Query != InsertResolvedSQL {
		t.Fatalf("calls = %d, want 2 with InsertResolvedSQL", len(exec.calls))
	}

	// Marshal error
	bad := []relationships.ResolvedRelationship{{Details: map[string]any{"bad": func() {}}}}
	if _, err := UpsertResolvedRelationships(ctx, exec, "gen-1", bad); err == nil {
		t.Fatalf("marshal error = nil, want marshal resolved details")
	} else {
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Fatalf("marshal error = %v, want wrapped *json.UnsupportedTypeError", err)
		}
	}

	// Exec error
	boom := errors.New("db down")
	failExec := &relationshipWriteExecutor{err: boom}
	if _, err := UpsertResolvedRelationships(ctx, failExec, "gen-1", rows[:1]); !errors.Is(err, boom) {
		t.Fatalf("exec error = %v, want %v", err, boom)
	}

	// RowsAffected error
	raErr := errors.New("rows affected unsupported")
	raExec := &relationshipWriteExecutor{results: []sql.Result{relationshipWriteResult{err: raErr}}}
	if _, err := UpsertResolvedRelationships(ctx, raExec, "gen-1", rows[:1]); !errors.Is(err, raErr) {
		t.Fatalf("rows affected error = %v, want %v", err, raErr)
	}
}

func TestDomainFamiliesForFactKindsAndPagingParity(t *testing.T) {
	t.Parallel()

	if ListFactsByKindPageSize != FactBatchSize || FactBatchSize != 500 {
		t.Fatalf("ListFactsByKindPageSize=%d FactBatchSize=%d, want 500", ListFactsByKindPageSize, FactBatchSize)
	}

	if got := DomainFamiliesForFactKinds(nil); !slices.Equal(got, AllDomainFamilies) {
		t.Fatalf("DomainFamiliesForFactKinds(nil) = %v, want AllDomainFamilies", got)
	}
	if got := DomainFamiliesForFactKinds([]string{"file", "unknown_kind"}); !slices.Equal(got, AllDomainFamilies) {
		t.Fatalf("DomainFamiliesForFactKinds(unknown) = %v, want fallback AllDomainFamilies", got)
	}
	if got := DomainFamiliesForFactKinds([]string{"file"}); !slices.Equal(got, []string{"code"}) {
		t.Fatalf("DomainFamiliesForFactKinds([file]) = %v, want [code]", got)
	}

	query := "WHERE domain_family IN (" + AllDomainFamiliesPredicateLiteral + ")"
	narrowed := NarrowDomainFamilyPredicate(query, []string{"code"})
	if narrowed != "WHERE domain_family IN ('code')" {
		t.Fatalf("NarrowDomainFamilyPredicate = %q", narrowed)
	}
	if lit := DomainFamilyListLiteral([]string{"bogus"}); lit != AllDomainFamiliesPredicateLiteral {
		t.Fatalf("DomainFamilyListLiteral(bogus) = %q, want fallback", lit)
	}

	if !strings.Contains(ProbeKubernetesTopologyReopenEpochQuery, "kubernetes_topology_materialization") ||
		!strings.Contains(SuccessorGuardCountQuery, "fact_records") {
		t.Fatal("shared reopen epoch or successor guard query missing expected table reference")
	}
}

func TestRetractTerraformModuleSourceEvidenceBindsKindAndWrapsErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	exec := &relationshipWriteExecutor{results: []sql.Result{relationshipWriteResult{affected: 2}}}
	kept := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
		RelationshipType: relationships.RelUsesModule,
		SourceRepoID:     "repo:src",
		TargetRepoID:     "repo:mod",
		Confidence:       0.98,
		Rationale:        "real module",
	}
	deleted, err := RetractTerraformModuleSourceEvidence(ctx, exec, "gen-1", "repo:src", []relationships.EvidenceFact{kept})
	if err != nil {
		t.Fatalf("RetractTerraformModuleSourceEvidence() error = %v", err)
	}
	if deleted != 2 || len(exec.calls) != 1 {
		t.Fatalf("deleted=%d calls=%d, want 2 and 1", deleted, len(exec.calls))
	}
	call := exec.calls[0]
	if call.Query != RetractTerraformRemoteStateEvidenceSQL {
		t.Fatalf("query = %q, want RetractTerraformRemoteStateEvidenceSQL", call.Query)
	}
	if call.Args[0] != "gen-1" ||
		call.Args[1] != string(relationships.RelUsesModule) ||
		call.Args[2] != string(relationships.EvidenceKindTerraformModuleSource) ||
		call.Args[3] != "repo:src" {
		t.Fatalf("args = %#v, want (gen-1, USES_MODULE, TERRAFORM_MODULE_SOURCE, repo:src)", call.Args[:4])
	}
	if _, err := RetractTerraformModuleSourceEvidence(ctx, exec, " ", "repo:src", nil); err == nil {
		t.Fatal("expected validation error for blank generationID")
	}
	boom := errors.New("delete failed")
	if _, err := RetractTerraformModuleSourceEvidence(ctx, &relationshipWriteExecutor{err: boom}, "gen-1", "repo:src", nil); !errors.Is(err, boom) {
		t.Fatalf("error = %v, want wrapped %v", err, boom)
	}
	raErr := errors.New("rows affected failed")
	raExec := &relationshipWriteExecutor{results: []sql.Result{relationshipWriteResult{err: raErr}}}
	if _, err := RetractTerraformModuleSourceEvidence(ctx, raExec, "gen-1", "repo:src", nil); !errors.Is(err, raErr) {
		t.Fatalf("rows affected error = %v, want wrapped %v", err, raErr)
	}
}
