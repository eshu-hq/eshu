// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package serviceevidence

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestWorkloadCandidatePreconditionBindsSignalKeysAsOneArray locks the #9697
// probe to its contract without text-matching quoting: the signal keys travel
// as ONE bound text[] argument derived from
// factload.WorkloadCandidateSignalKeys, and no key text is interpolated into
// the SQL. The previous assertion (each key appears as 'key' in the query)
// passed on a statement PostgreSQL rejects as a syntax error (#9986), so this
// test asserts the arguments the store actually sends. SQL validity itself is
// proven against a real planner by TestScopeMayHoldWorkloadCandidatesLive.
func TestWorkloadCandidatePreconditionBindsSignalKeysAsOneArray(t *testing.T) {
	t.Parallel()

	store, database := probeFakeStore(true)
	if _, err := store.ScopeMayHoldWorkloadCandidates(context.Background(), "scope-1", "gen-1"); err != nil {
		t.Fatalf("ScopeMayHoldWorkloadCandidates: %v", err)
	}
	if len(database.Queries) != 1 {
		t.Fatalf("queries = %d, want 1 single-statement probe", len(database.Queries))
	}
	call := database.Queries[0]
	if call.Query != workloadCandidatePreconditionQuery() {
		t.Fatal("the store must send the shipped precondition query verbatim")
	}
	if len(call.Args) != 6 {
		t.Fatalf("probe args = %v, want [scope generation signal-keys array-keys presence-keys token-keys]", call.Args)
	}

	for i, class := range []struct {
		name string
		keys []string
	}{
		{"signal keys", factload.WorkloadCandidateSignalKeys},
		{"array-bucket keys", factload.WorkloadCandidateArrayBucketKeys},
		{"presence keys", factload.WorkloadCandidatePresenceKeys},
		{"token keys", factload.WorkloadCandidateTokenKeys},
	} {
		arg := call.Args[2+i]
		valuer, ok := arg.(driver.Valuer)
		if !ok {
			t.Fatalf("%s arg = %T, want a driver.Valuer text array (one bound parameter)", class.name, arg)
		}
		literal, err := valuer.Value()
		if err != nil {
			t.Fatalf("%s arg Value(): %v", class.name, err)
		}
		encoded, ok := literal.(string)
		if !ok {
			t.Fatalf("%s arg literal = %T, want a text array literal", class.name, literal)
		}
		want, err := array.StringArray(class.keys).Value()
		if err != nil {
			t.Fatalf("expected literal Value(): %v", err)
		}
		if encoded != want {
			t.Fatalf("%s arg = %q, want %q derived from factload", class.name, encoded, want)
		}
		for _, key := range class.keys {
			if !strings.Contains(encoded, `"`+key+`"`) {
				t.Errorf("%s array misses key %q", class.name, key)
			}
		}
	}
	for _, key := range factload.WorkloadCandidateSignalKeys {
		if strings.Contains(call.Query, key) {
			t.Errorf("query interpolates signal key %q: keys must travel only in the bound arrays", key)
		}
	}
}

// TestWorkloadCandidatePreconditionQueryShape pins the structural predicates
// and the parameter contract: every placeholder the SQL uses is supplied, the
// value tests read the bound key arrays, and the performance shape (two
// equality partitions, one jsonb_to_record read on the file side, EXISTS) is kept.
func TestWorkloadCandidatePreconditionQueryShape(t *testing.T) {
	t.Parallel()

	query := workloadCandidatePreconditionQuery()
	if !strings.HasPrefix(query, "SELECT EXISTS (") {
		t.Fatalf("precondition query = %q, want the derived EXISTS prefix", query)
	}
	for _, fragment := range []string{
		"(repo.domain_family = 'code' OR repo.domain_family IS NULL)",
		"(f.domain_family = 'code' OR f.domain_family IS NULL)",
		"fact_kind = 'repository'",
		"fact_kind = 'file'",
		"payload->>'graph_id'",
		"payload->>'name'",
		"jsonb_to_record(f.payload) AS x(repo_id text, relative_path text, parsed_file_data jsonb)",
		"x.repo_id = repo.payload->>'graph_id'",
		"x.relative_path ~",
		"?| $3::text[]",
		"unnest($4::text[])",
		"unnest($5::text[])",
		"unnest($6::text[])",
		"jsonb_typeof(x.parsed_file_data) = 'object'",
		"<> '[]'::jsonb",
	} {
		if !strings.Contains(query, fragment) {
			t.Errorf("precondition query misses predicate %q", fragment)
		}
	}
	maxPlaceholder := 0
	for _, match := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(query, -1) {
		n, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatalf("placeholder %q: %v", match[0], err)
		}
		if n > maxPlaceholder {
			maxPlaceholder = n
		}
	}
	if maxPlaceholder != 6 {
		t.Fatalf("highest placeholder = $%d, want $6 (scope, generation, four key arrays)", maxPlaceholder)
	}
}

func probeFakeStore(mayHold bool) (WorkloadCandidateStore, *fake.ExecQueryer) {
	database := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{{mayHold}}},
		},
	}
	return NewWorkloadCandidateStore(database), database
}

// TestScopeMayHoldWorkloadCandidatesTrue serves a true probe row and expects
// true with the scope/generation arguments passed through.
func TestScopeMayHoldWorkloadCandidatesTrue(t *testing.T) {
	t.Parallel()

	store, database := probeFakeStore(true)
	mayHold, err := store.ScopeMayHoldWorkloadCandidates(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("ScopeMayHoldWorkloadCandidates: %v", err)
	}
	if !mayHold {
		t.Fatal("mayHold = false, want true for a true probe row")
	}
	if len(database.Queries) != 1 {
		t.Fatalf("queries = %d, want 1 single-statement probe", len(database.Queries))
	}
	got := database.Queries[0]
	if len(got.Args) < 2 || got.Args[0] != "scope-1" || got.Args[1] != "gen-1" {
		t.Fatalf("probe args = %v, want [scope-1 gen-1]", got.Args)
	}
}

// TestScopeMayHoldWorkloadCandidatesFalse serves a false probe row and
// expects false: the caller takes the normal load, then the post-load gates.
func TestScopeMayHoldWorkloadCandidatesFalse(t *testing.T) {
	t.Parallel()

	store, _ := probeFakeStore(false)
	mayHold, err := store.ScopeMayHoldWorkloadCandidates(context.Background(), "scope-1", "gen-1")
	if err != nil {
		t.Fatalf("ScopeMayHoldWorkloadCandidates: %v", err)
	}
	if mayHold {
		t.Fatal("mayHold = true, want false for a false probe row")
	}
}

func TestProjectedWorkloadAndOverlayQueriesShape(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                string
		query               string
		expectSingleDetoast bool
		fragments           []string
	}{
		{
			name:                "workload_first_page",
			query:               listScopeWorkloadCandidateFactsFirstPageQuery,
			expectSingleDetoast: true,
			fragments: []string{
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_kind IN ('repository', 'file')",
				"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
				"jsonb_to_record(",
				"'repo_id', top.repo_id",
				"'relative_path', top.relative_path",
				"'language', top.language",
				"'k8s_resources'",
				"'argocd_applications'",
				"'argocd_applicationsets'",
				"'kustomize_overlays'",
				"'chart_type'",
				"'dockerfile_stages'",
				"'artifact_type'",
				"'docker_compose_services'",
				"'cloudformation_resources'",
				"'cloudformation_parameters'",
				"'cloudformation_outputs'",
				"'cloudformation_cross_stack_imports'",
				"'cloudformation_cross_stack_exports'",
				"'pipeline_calls'",
				"'framework_semantics'",
				"'source'",
				"ORDER BY f.observed_at ASC, f.fact_id ASC",
			},
		},
		{
			name:  "workload_tail_keys",
			query: listScopeWorkloadCandidateTailKeysQuery,
			fragments: []string{
				"SELECT fact_id",
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_kind IN ('repository', 'file')",
				"(observed_at, fact_id) > ($3::timestamptz, $4::text)",
			},
		},
		{
			name:                "workload_hydrate",
			query:               HydrateScopeWorkloadCandidateFactsByIDsQuery,
			expectSingleDetoast: true,
			fragments: []string{
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_id = ANY($1::text[])",
				"(scope_id || '') = $2",
				"(generation_id || '') = $3",
				"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
				"jsonb_to_record(",
			},
		},
		{
			name:                "overlay_first_page",
			query:               listScopeOverlayEnvironmentFileFactsFirstPageQuery,
			expectSingleDetoast: true,
			fragments: []string{
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_kind = 'file'",
				"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
				"jsonb_to_record(",
				"'repo_id', top.repo_id",
				"'relative_path', top.relative_path",
				"'argocd_applications'",
				"'argocd_applicationsets'",
				"'kustomize_overlays'",
				"ORDER BY f.observed_at ASC, f.fact_id ASC",
			},
		},
		{
			name:  "overlay_tail_keys",
			query: listScopeOverlayEnvironmentFileTailKeysQuery,
			fragments: []string{
				"SELECT fact_id",
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_kind = 'file'",
				"(observed_at, fact_id) > ($3::timestamptz, $4::text)",
			},
		},
		{
			name:                "overlay_hydrate",
			query:               HydrateScopeOverlayEnvironmentFileFactsByIDsQuery,
			expectSingleDetoast: true,
			fragments: []string{
				"(domain_family = 'code' OR domain_family IS NULL)",
				"fact_id = ANY($1::text[])",
				"(scope_id || '') = $2",
				"(generation_id || '') = $3",
				"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
				"jsonb_to_record(",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, fragment := range tc.fragments {
				if !strings.Contains(tc.query, fragment) {
					t.Errorf("%s query missing %q", tc.name, fragment)
				}
			}
			if tc.expectSingleDetoast {
				if got := strings.Count(tc.query, "f.payload"); got != 1 {
					t.Errorf("%s references f.payload %d times, want 1 (single-detoast lateral)", tc.name, got)
				}
			}
		})
	}
	for _, forbidden := range []string{"'source'", "'framework_semantics'", "'k8s_resources'"} {
		if strings.Contains(listScopeOverlayEnvironmentFileFactsFirstPageQuery, forbidden) {
			t.Errorf("overlay query must not project unrelated key %s", forbidden)
		}
	}
}

func TestListScopeProjectedCodeFactsPaginationAndValidation(t *testing.T) {
	t.Parallel()

	if _, err := NewWorkloadCandidateStore(nil).ListScopeWorkloadCandidateFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("nil db must fail for ListScopeWorkloadCandidateFacts")
	}
	if _, err := NewWorkloadCandidateStore(nil).ListScopeOverlayEnvironmentFileFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("nil db must fail for ListScopeOverlayEnvironmentFileFacts")
	}

	emptyDB := &fake.ExecQueryer{}
	emptyStore := NewWorkloadCandidateStore(emptyDB)
	if got, err := emptyStore.ListScopeWorkloadCandidateFacts(context.Background(), " ", "g"); err != nil || len(got) != 0 {
		t.Fatalf("blank scope = (%v, %v), want empty nil error", got, err)
	}
	if got, err := emptyStore.ListScopeOverlayEnvironmentFileFacts(context.Background(), "s", " "); err != nil || len(got) != 0 {
		t.Fatalf("blank gen = (%v, %v), want empty nil error", got, err)
	}
	if len(emptyDB.Queries) != 0 {
		t.Fatalf("blank args issued %d queries, want 0", len(emptyDB.Queries))
	}

	observedAt := time.Date(2026, time.August, 2, 12, 0, 0, 0, time.UTC)
	rowFor := func(id, kind string) []any {
		return []any{
			id, "scope-1", "gen-1", kind, "key-" + id, "1.0.0", "git", int64(1), "high",
			"git", "src-" + id, "", "", observedAt, false, []byte(`{"repo_id":"r1"}`),
		}
	}
	db := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{rowFor("f1", "repository"), rowFor("f2", "file")}},
			{Data: [][]any{{"f3"}, {"f4"}, {"f5"}}},
			{Data: [][]any{rowFor("f3", "file"), rowFor("f4", "file")}},
			{Data: [][]any{rowFor("f5", "file")}},
		},
	}
	got, err := NewWorkloadCandidateStore(db).listScopeProjectedCodeFacts(
		context.Background(), "scope-1", "gen-1", 2, workloadCandidateFactQueries,
	)
	if err != nil {
		t.Fatalf("listScopeProjectedCodeFacts: %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want 5", len(got))
	}
	if len(db.Queries) != 4 {
		t.Fatalf("queries = %d, want 4 (first page + tail keys + 2 hydrate chunks)", len(db.Queries))
	}
	if db.Queries[0].Query != listScopeWorkloadCandidateFactsFirstPageQuery {
		t.Fatal("query 0 must use workload first-page SQL")
	}
	if db.Queries[1].Query != listScopeWorkloadCandidateTailKeysQuery {
		t.Fatal("query 1 must use workload tail-keys SQL")
	}
	if db.Queries[2].Query != HydrateScopeWorkloadCandidateFactsByIDsQuery || db.Queries[3].Query != HydrateScopeWorkloadCandidateFactsByIDsQuery {
		t.Fatal("queries 2 and 3 must use workload hydrate SQL")
	}
}

type projectedErrRows struct {
	nextLeft int
	scanErr  error
	rowsErr  error
}

func (r *projectedErrRows) Next() bool {
	if r.nextLeft <= 0 {
		return false
	}
	r.nextLeft--
	return true
}

func (r *projectedErrRows) Scan(_ ...any) error { return r.scanErr }
func (r *projectedErrRows) Err() error          { return r.rowsErr }
func (r *projectedErrRows) Close() error        { return nil }

type projectedErrQueryer struct {
	queryErr error
	rows     db.Rows
}

func (q projectedErrQueryer) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (q projectedErrQueryer) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	if q.queryErr != nil {
		return nil, q.queryErr
	}
	return q.rows, nil
}

func TestListScopeProjectedCodeFactsWrapsErrors(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("projected-sentinel")
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{
			name: "page_query_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{queryErr: sentinel}).queryProjectedCodeFactsPage(
					context.Background(), "page", "SELECT 1", 1,
				)
				return err
			},
		},
		{
			name: "page_scan_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{rows: &projectedErrRows{nextLeft: 1, scanErr: sentinel}}).queryProjectedCodeFactsPage(
					context.Background(), "page", "SELECT 1", 1,
				)
				return err
			},
		},
		{
			name: "page_rows_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{rows: &projectedErrRows{rowsErr: sentinel}}).queryProjectedCodeFactsPage(
					context.Background(), "page", "SELECT 1", 1,
				)
				return err
			},
		},
		{
			name: "tail_query_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{queryErr: sentinel}).queryProjectedCodeFactTailKeys(
					context.Background(), "tail", "SELECT 1", "s", "g", time.Now().UTC(), "f1",
				)
				return err
			},
		},
		{
			name: "tail_scan_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{rows: &projectedErrRows{nextLeft: 1, scanErr: sentinel}}).queryProjectedCodeFactTailKeys(
					context.Background(), "tail", "SELECT 1", "s", "g", time.Now().UTC(), "f1",
				)
				return err
			},
		},
		{
			name: "tail_rows_err",
			run: func() error {
				_, err := NewWorkloadCandidateStore(projectedErrQueryer{rows: &projectedErrRows{rowsErr: sentinel}}).queryProjectedCodeFactTailKeys(
					context.Background(), "tail", "SELECT 1", "s", "g", time.Now().UTC(), "f1",
				)
				return err
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.run(); !errors.Is(err, sentinel) {
				t.Fatalf("%s err = %v, want wrapped sentinel", tc.name, err)
			}
		})
	}
}
