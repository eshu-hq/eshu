// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/facts/semantic"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestBuildDocumentationFactsSQLSplitsActiveJoinTargetRefsByPartialIndex pins
// the #11825 statement shape: when an active_join read carries target-ref
// filters without a specific fact_kind, the 7-kind IN (...) clause is split
// into four disjoint UNION ALL branches matching the three partial GIN indexes
// and the documentation_source partial index, with bounded per-branch limits
// and outer ORDER BY / LIMIT / OFFSET.
func TestBuildDocumentationFactsSQLSplitsActiveJoinTargetRefsByPartialIndex(t *testing.T) {
	t.Parallel()

	updatedSince := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name            string
		filter          documentationFactFilter
		wantBranchLimit int
		wantOuterLimit  int
		wantOffset      int
		wantFragments   []string
	}{
		{
			name: "repository anchor default offset",
			filter: documentationFactFilter{
				Repository: "repository:r_12345678",
				Limit:      10,
				Offset:     0,
			},
			wantBranchLimit: 11,
			wantOuterLimit:  11,
			wantOffset:      0,
		},
		{
			name: "repository anchor with offset and filters and grants",
			filter: documentationFactFilter{
				Repository:           "repository:r_12345678",
				SourceID:             "doc-source:git:repository:r_12345678",
				DocumentID:           "doc:1",
				SectionID:            "sec:1",
				Query:                "runbook",
				UpdatedSince:         &updatedSince,
				AllowedRepositoryIDs: []string{"repository:r_12345678"},
				AllowedScopeIDs:      []string{"git-repository-scope:repository:r_12345678"},
				Limit:                10,
				Offset:               25,
			},
			wantBranchLimit: 36,
			wantOuterLimit:  11,
			wantOffset:      25,
			wantFragments: []string{
				"fact_records.payload->>'source_id' = $",
				"fact_records.payload->>'document_id' = $",
				"fact_records.payload->>'section_id' = $",
				"LOWER(",
				"fact_records.observed_at >= $",
				"fact_records.scope_id IN (",
			},
		},
		{
			name: "service anchor default limit",
			filter: documentationFactFilter{
				ServiceID: "service:payments",
				Offset:    5,
			},
			wantBranchLimit: 56,
			wantOuterLimit:  51,
			wantOffset:      5,
		},
		{
			name: "explicit target anchor",
			filter: documentationFactFilter{
				TargetKind: "workload",
				TargetID:   "workload:payments-api",
				Limit:      7,
				Offset:     14,
			},
			wantBranchLimit: 22,
			wantOuterLimit:  8,
			wantOffset:      14,
		},
		{
			name: "large offset clamps branch limit without overflow",
			filter: documentationFactFilter{
				Repository: "repository:r_12345678",
				Limit:      10,
				Offset:     math.MaxInt,
			},
			wantBranchLimit: math.MaxInt,
			wantOuterLimit:  11,
			wantOffset:      math.MaxInt,
		},
	}

	collectedKinds := "'" + docs.DocumentFactKind + "', '" + docs.SectionFactKind + "', '" + docs.LinkFactKind + "'"
	targetKinds := "'" + docs.EntityMentionFactKind + "', '" + docs.ClaimCandidateFactKind + "'"
	semanticKind := "'" + semantic.SemanticDocumentationObservationFactKind + "'"
	sourceKind := "'" + docs.SourceFactKind + "'"

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			query, args := buildDocumentationFactsSQL(tc.filter)
			branches := strings.Split(query, "UNION ALL")
			if len(branches) != 4 {
				t.Fatalf("statement has %d UNION ALL branches, want 4:\n%s", len(branches), query)
			}

			expectedKinds := []struct {
				name, wantClause string
				forbid           []string
			}{
				{"collected GIN", "fact_records.fact_kind IN (" + collectedKinds + ")", []string{docs.EntityMentionFactKind, docs.ClaimCandidateFactKind, semantic.SemanticDocumentationObservationFactKind, docs.SourceFactKind}},
				{"target GIN", "fact_records.fact_kind IN (" + targetKinds + ")", []string{docs.DocumentFactKind, docs.SectionFactKind, docs.LinkFactKind, semantic.SemanticDocumentationObservationFactKind, docs.SourceFactKind}},
				{"semantic GIN", "fact_records.fact_kind = " + semanticKind, []string{docs.DocumentFactKind, docs.SectionFactKind, docs.LinkFactKind, docs.EntityMentionFactKind, docs.ClaimCandidateFactKind, docs.SourceFactKind}},
				{"source partial index", "fact_records.fact_kind = " + sourceKind, []string{docs.DocumentFactKind, docs.SectionFactKind, docs.LinkFactKind, docs.EntityMentionFactKind, docs.ClaimCandidateFactKind, semantic.SemanticDocumentationObservationFactKind}},
			}

			if len(args) < 3 {
				t.Fatalf("args = %#v, want at least 3 trailing pagination args", args)
			}
			branchLimitParam := len(args) - 2
			outerLimitParam := len(args) - 1
			offsetParam := len(args)

			branchLimit, ok := args[branchLimitParam-1].(int)
			if !ok || branchLimit <= 0 || branchLimit != tc.wantBranchLimit {
				t.Fatalf("branch limit arg = %#v, want positive %d (args=%#v)", args[branchLimitParam-1], tc.wantBranchLimit, args)
			}
			if got := args[outerLimitParam-1]; got != tc.wantOuterLimit {
				t.Fatalf("outer limit arg = %#v, want %d (args=%#v)", got, tc.wantOuterLimit, args)
			}
			if got := args[offsetParam-1]; got != tc.wantOffset {
				t.Fatalf("offset arg = %#v, want %d (args=%#v)", got, tc.wantOffset, args)
			}

			wantBranchLimitSQL := fmt.Sprintf("LIMIT $%d", branchLimitParam)
			for i, spec := range expectedKinds {
				branch := branches[i]
				if !strings.Contains(branch, spec.wantClause) {
					t.Fatalf("branch %d (%s) missing kind clause %q:\n%s", i, spec.name, spec.wantClause, branch)
				}
				for _, forbidden := range spec.forbid {
					if strings.Contains(branch, "'"+forbidden+"'") {
						t.Fatalf("branch %d (%s) must not include %q:\n%s", i, spec.name, forbidden, branch)
					}
				}
				if got := strings.Count(branch, "JOIN ingestion_scopes"); got != 1 {
					t.Fatalf("branch %d (%s) joins ingestion_scopes %d times, want 1:\n%s", i, spec.name, got, branch)
				}
				if strings.Contains(branch, "LEFT JOIN") {
					t.Fatalf("branch %d (%s) must use INNER JOIN, not LEFT JOIN:\n%s", i, spec.name, branch)
				}
				for _, required := range append([]string{
					"ingestion_scopes.active_generation_id = fact_records.generation_id",
					"fact_records.is_tombstone = FALSE",
					"fact_records.payload @>",
					"ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC",
					wantBranchLimitSQL,
				}, tc.wantFragments...) {
					if !strings.Contains(branch, required) {
						t.Fatalf("branch %d (%s) missing %q:\n%s", i, spec.name, required, branch)
					}
				}
				orderIdx := strings.Index(branch, "ORDER BY fact_records.observed_at DESC")
				for _, frag := range tc.wantFragments {
					if idx := strings.Index(branch, frag); idx < 0 || idx > orderIdx {
						t.Fatalf("branch %d (%s) fragment %q must appear before ORDER BY:\n%s", i, spec.name, frag, branch)
					}
				}
			}

			wantOuterTail := fmt.Sprintf(
				"ORDER BY documentation_facts.observed_at DESC, documentation_facts.fact_id DESC\nLIMIT $%d OFFSET $%d",
				outerLimitParam, offsetParam,
			)
			if !strings.Contains(query, wantOuterTail) {
				t.Fatalf("outer query missing %q:\n%s", wantOuterTail, query)
			}
		})
	}
}

// TestBuildDocumentationFactsSQLUnionCoversExactCollectedKindSet proves the
// four UNION ALL branches partition the exact 7-kind collected allowlist with
// zero omitted and zero duplicated kinds.
func TestBuildDocumentationFactsSQLUnionCoversExactCollectedKindSet(t *testing.T) {
	t.Parallel()

	query, _ := buildDocumentationFactsSQL(documentationFactFilter{
		Repository: "repository:r_12345678",
		Limit:      10,
	})
	branches := strings.Split(query, "UNION ALL")
	if len(branches) != 4 {
		t.Fatalf("expected 4 UNION ALL branches, got %d:\n%s", len(branches), query)
	}

	var allowlist []string
	for _, tok := range strings.Split(documentationCollectedFactKindSQLList(), ",") {
		kind := strings.Trim(strings.TrimSpace(tok), "'")
		if kind != "" {
			allowlist = append(allowlist, kind)
		}
	}
	for _, kind := range allowlist {
		count := 0
		for _, branch := range branches {
			if strings.Contains(branch, "'"+kind+"'") {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("collected kind %q appears in %d branches, want exactly 1:\n%s", kind, count, query)
		}
	}
}

// TestBuildDocumentationFactsSQLUnionMatchesPartialIndexMigrations binds each
// of the three GIN branches to its migration index predicate.
func TestBuildDocumentationFactsSQLUnionMatchesPartialIndexMigrations(t *testing.T) {
	t.Parallel()

	collectedMig := normalizeSQLWhitespace(migrationSQLByName(t, "fact_records_documentation_collected_target_refs_idx"))
	for _, frag := range []string{
		"USING GIN (payload jsonb_path_ops)",
		"WHERE fact_kind IN ('documentation_document', 'documentation_section', 'documentation_link') AND is_tombstone = FALSE",
	} {
		if !strings.Contains(collectedMig, frag) {
			t.Fatalf("collected GIN migration missing %q:\n%s", frag, collectedMig)
		}
	}

	semanticMig := normalizeSQLWhitespace(migrationSQLByName(t, "fact_records_documentation_semantic_target_refs_idx"))
	for _, frag := range []string{
		"USING GIN (payload jsonb_path_ops)",
		"WHERE fact_kind = 'semantic.documentation_observation' AND is_tombstone = FALSE",
	} {
		if !strings.Contains(semanticMig, frag) {
			t.Fatalf("semantic GIN migration missing %q:\n%s", frag, semanticMig)
		}
	}
}

// TestBuildDocumentationFactsSQLKeepsSingleSelectOutsideActiveJoinTargetRefs
// ensures only active_join + target refs + empty FactKind takes the UNION ALL.
func TestBuildDocumentationFactsSQLKeepsSingleSelectOutsideActiveJoinTargetRefs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		filter documentationFactFilter
	}{
		{"active_scope with repo", documentationFactFilter{ScopeID: "scope:a", Repository: "repository:r_1", Limit: 10}},
		{"explicit generation with repo", documentationFactFilter{GenerationID: "gen:1", Repository: "repository:r_1", Limit: 10}},
		{"single kind with repo", documentationFactFilter{FactKind: docs.DocumentFactKind, Repository: "repository:r_1", Limit: 10}},
		{"source kind with repo", documentationFactFilter{FactKind: docs.SourceFactKind, Repository: "repository:r_1", Limit: 10}},
		{"source_id only active_join", documentationFactFilter{SourceID: "doc-source:1", Limit: 10}},
		{"active_probe source listing", documentationFactFilter{FactKind: docs.SourceFactKind, Limit: 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			query, _ := buildDocumentationFactsSQL(tc.filter)
			if strings.Contains(query, "UNION ALL") {
				t.Fatalf("%s unexpectedly emitted UNION ALL:\n%s", tc.name, query)
			}
		})
	}
}

// capturingDocRepoScopeReadStore records the exact SQL and args the resolver
// sends so unit tests can assert bare-ID candidate expansion directly.
type capturingDocRepoScopeReadStore struct {
	stubDocRepoScopeReadStore
	lastQuery string
	lastArgs  []any
}

func (s *capturingDocRepoScopeReadStore) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	s.lastQuery = query
	s.lastArgs = append([]any(nil), args...)
	return s.stubDocRepoScopeReadStore.QueryContext(ctx, query, args...)
}

// TestResolveDocumentationRepositoryScopeNormalizesBareRepoID pins the #11825
// bare-ID lookup contract: ?repo=r_<hash> queries raw, repository:<id>, and
// git-repository-scope:repository:<id> candidates, canonicalizes the matched
// scope and repo ID, and stays fail-closed on ambiguous or missing scopes.
func TestResolveDocumentationRepositoryScopeNormalizesBareRepoID(t *testing.T) {
	t.Parallel()
	const scopeID = "git-repository-scope:repository:r_12345678"
	const repoID = "repository:r_12345678"
	singleRow := [][]string{{scopeID, repoID}}

	for _, tc := range []struct {
		name         string
		repo         string
		rows         [][]string
		wantResolved bool
		wantScopeID  string
		wantRepo     string
		wantArgs     []any
		checkSQL     bool
	}{
		{
			name: "bare r_hash resolves to git-repository-scope and canonical repo ID",
			repo: "r_12345678", rows: singleRow, wantResolved: true, wantScopeID: scopeID, wantRepo: repoID,
			wantArgs: []any{"r_12345678", repoID, scopeID}, checkSQL: true,
		},
		{
			name: "canonical repository:r_hash also probes git-repository-scope",
			repo: repoID, rows: singleRow, wantResolved: true, wantScopeID: scopeID, wantRepo: repoID,
			wantArgs: []any{repoID, repoID, scopeID},
		},
		{
			name: "git-repository-scope id does not widen to other ref scopes",
			repo: scopeID, rows: singleRow, wantResolved: true, wantScopeID: scopeID, wantRepo: scopeID,
			wantArgs: []any{scopeID, scopeID, scopeID},
		},
		{
			name: "ambiguous bare repo ID stays fail-closed",
			repo: "r_ambig001",
			rows: [][]string{
				{"git-repository-scope:repository:r_ambig001", "repository:r_ambig001"},
				{"git-repository-scope:repository:r_ambig001@release", "repository:r_ambig001"},
			},
		},
		{name: "missing bare repo ID stays fail-closed", repo: "r_missing0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := documentationFactFilter{Repository: tc.repo, Limit: 10}
			store := &capturingDocRepoScopeReadStore{stubDocRepoScopeReadStore: stubDocRepoScopeReadStore{rows: tc.rows}}
			got, resolved := resolveDocumentationRepositoryScope(context.Background(), store, before)
			if resolved != tc.wantResolved {
				t.Fatalf("resolved = %v, want %v", resolved, tc.wantResolved)
			}
			if !tc.wantResolved {
				if !reflect.DeepEqual(got, before) {
					t.Fatalf("unresolved filter mutated: %#v", got)
				}
				return
			}
			if got.ScopeID != tc.wantScopeID || got.Repository != tc.wantRepo {
				t.Fatalf("got = (%q, %q), want (%q, %q)", got.ScopeID, got.Repository, tc.wantScopeID, tc.wantRepo)
			}
			if !reflect.DeepEqual(store.lastArgs, tc.wantArgs) {
				t.Fatalf("lookup args = %#v, want %#v", store.lastArgs, tc.wantArgs)
			}
			if tc.checkSQL {
				for _, frag := range []string{
					"scope_id IN ($1, $2, $3)", "source_key IN ($1, $2)",
					"payload->>'repo' IN ($1, $2)", "payload->>'repo_id' IN ($1, $2)", "LIMIT 2",
				} {
					if !strings.Contains(store.lastQuery, frag) {
						t.Fatalf("lookup SQL missing %q:\n%s", frag, store.lastQuery)
					}
				}
			}
		})
	}
}

type scopedDocRepoScopeRow struct{ scopeID, canonical, repo, repoID string }

type grantAwareDocRepoScopeReadStore struct {
	stubDocRepoScopeReadStore
	allRows   []scopedDocRepoScopeRow
	lastQuery string
	lastArgs  []any
}

func (s *grantAwareDocRepoScopeReadStore) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	s.lastQuery, s.lastArgs = query, append([]any(nil), args...)
	granted := map[string]struct{}{}
	hasGrantClause := strings.Contains(query, "ingestion_scopes.scope_id IN ($4")
	if hasGrantClause && len(args) > 3 {
		for _, a := range args[3:] {
			if v, ok := a.(string); ok {
				granted[v] = struct{}{}
			}
		}
	}
	matched := make([][]string, 0, 2)
	for _, r := range s.allRows {
		if hasGrantClause {
			_, okS := granted[r.scopeID]
			_, okR := granted[r.repo]
			_, okID := granted[r.repoID]
			if !okS && !okR && !okID {
				continue
			}
		}
		matched = append(matched, []string{r.scopeID, r.canonical})
		if len(matched) == 2 {
			break
		}
	}
	s.rows = matched
	return s.stubDocRepoScopeReadStore.QueryContext(ctx, query, args...)
}

func TestResolveDocumentationRepositoryScopeEnforcesScopedGrants(t *testing.T) {
	t.Parallel()
	secret := scopedDocRepoScopeRow{"git-repository-scope:repository:r_secret01", "repository:r_secret01", "", "repository:r_secret01"}
	sharedMain := scopedDocRepoScopeRow{"git-repository-scope:repository:r_shared01", "repository:r_shared01", "", "repository:r_shared01"}
	sharedRel := scopedDocRepoScopeRow{"git-repository-scope:repository:r_shared01@release", "repository:r_shared01", "", "repository:r_shared01"}
	for _, tc := range []struct {
		name         string
		rows         []scopedDocRepoScopeRow
		filter       documentationFactFilter
		wantResolved bool
		wantScopeID  string
		wantRepo     string
		wantArgs     []any
	}{
		{
			name:     "ungranted bare repo ID does not resolve",
			rows:     []scopedDocRepoScopeRow{secret},
			filter:   documentationFactFilter{Repository: "r_secret01", AllowedRepositoryIDs: []string{"repository:r_allowed1"}, Limit: 10},
			wantArgs: []any{"r_secret01", "repository:r_secret01", secret.scopeID, "repository:r_allowed1"},
		},
		{
			name:         "granted bare repo ID resolves with ungranted sibling scope",
			rows:         []scopedDocRepoScopeRow{sharedMain, sharedRel},
			filter:       documentationFactFilter{Repository: "r_shared01", AllowedScopeIDs: []string{sharedMain.scopeID}, Limit: 10},
			wantResolved: true,
			wantScopeID:  sharedMain.scopeID,
			wantRepo:     "repository:r_shared01",
			wantArgs:     []any{"r_shared01", "repository:r_shared01", sharedMain.scopeID, sharedMain.scopeID},
		},
		{
			name:     "ungranted canonical repository id does not resolve",
			rows:     []scopedDocRepoScopeRow{secret},
			filter:   documentationFactFilter{Repository: "repository:r_secret01", AllowedScopeIDs: []string{"scope:confluence-eng"}, Limit: 10},
			wantArgs: []any{"repository:r_secret01", "repository:r_secret01", secret.scopeID, "scope:confluence-eng"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &grantAwareDocRepoScopeReadStore{allRows: tc.rows}
			got, resolved := resolveDocumentationRepositoryScope(context.Background(), store, tc.filter)
			if resolved != tc.wantResolved {
				t.Fatalf("resolved = %v, want %v (got=%+v, query=%s)", resolved, tc.wantResolved, got, store.lastQuery)
			}
			if !tc.wantResolved {
				if got.ScopeID != "" || !reflect.DeepEqual(got, tc.filter) {
					t.Fatalf("ungranted filter mutated: %+v", got)
				}
			} else if got.ScopeID != tc.wantScopeID || got.Repository != tc.wantRepo {
				t.Fatalf("got = (%q, %q), want (%q, %q)", got.ScopeID, got.Repository, tc.wantScopeID, tc.wantRepo)
			}
			if !reflect.DeepEqual(store.lastArgs, tc.wantArgs) {
				t.Fatalf("lookup args = %#v, want %#v", store.lastArgs, tc.wantArgs)
			}
			for _, frag := range []string{
				"(scope_id IN ($1, $2, $3)",
				"OR payload->>'repo_id' IN ($1, $2))",
				"AND (ingestion_scopes.scope_id IN ($4)",
				"ingestion_scopes.payload->>'repo' IN ($4)",
				"ingestion_scopes.payload->>'repo_id' IN ($4)",
			} {
				if !strings.Contains(store.lastQuery, frag) {
					t.Fatalf("scoped lookup SQL missing %q:\n%s", frag, store.lastQuery)
				}
			}
		})
	}
}
