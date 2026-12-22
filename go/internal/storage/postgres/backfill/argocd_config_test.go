// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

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

type cursorParityStub struct {
	allActive    []ScopeGenerationPartition
	cursorCalls  [][3]any
	parityAudits [][]ScopeGenerationPartition
}

func (s *cursorParityStub) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == BackfillArgoCDManifestScopeIndexBatchQuery {
		return stubRowsAffected(0), nil
	}
	return nil, fmt.Errorf("unexpected exec: %s", firstLine(query))
}

func (s *cursorParityStub) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case ListArgoCDManifestScopeIndexParitySampleQuery:
		if len(args) != 3 {
			return nil, fmt.Errorf("parity sample args len = %d, want 3 (cursorScope, cursorGen, limit)", len(args))
		}
		cursorScope, _ := args[0].(string)
		cursorGen, _ := args[1].(string)
		limit, _ := args[2].(int)
		s.cursorCalls = append(s.cursorCalls, [3]any{cursorScope, cursorGen, limit})
		var rows [][]any
		for _, p := range s.allActive {
			if p.ScopeID > cursorScope || (p.ScopeID == cursorScope && p.GenerationID > cursorGen) {
				rows = append(rows, []any{p.ScopeID, p.GenerationID})
				if len(rows) == limit {
					break
				}
			}
		}
		return &queueFakeRows{rows: rows}, nil
	case LookupArgoCDManifestScopeIndexQuery:
		scopes, _ := args[0].(array.StringArray)
		gens, _ := args[1].(array.StringArray)
		var rows [][]any
		var batch []ScopeGenerationPartition
		for i := range scopes {
			rows = append(rows, []any{scopes[i], gens[i], true, false})
			batch = append(batch, ScopeGenerationPartition{ScopeID: scopes[i], GenerationID: gens[i]})
		}
		s.parityAudits = append(s.parityAudits, batch)
		return &queueFakeRows{rows: rows}, nil
	case CountActiveUnindexedArgoCDPartitionsQuery:
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	case ListArgoCDBearingPartitionsParityOracleQuery:
		return &queueFakeRows{}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", firstLine(query))
	}
}

func TestArgoCDManifestScopeIndexMaintainerParityCursorRotationAndWrapAround(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WHERE (idx.scope_id, idx.generation_id) > ($1::text, $2::text)",
		"ORDER BY idx.scope_id ASC, idx.generation_id ASC",
		"LIMIT $3",
	} {
		if !strings.Contains(ListArgoCDManifestScopeIndexParitySampleQuery, want) {
			t.Fatalf("ListArgoCDManifestScopeIndexParitySampleQuery missing %q:\n%s", want, ListArgoCDManifestScopeIndexParitySampleQuery)
		}
	}
	if strings.Contains(ListArgoCDManifestScopeIndexParitySampleQuery, "updated_at") {
		t.Fatalf("ListArgoCDManifestScopeIndexParitySampleQuery must not sort on unindexed updated_at:\n%s", ListArgoCDManifestScopeIndexParitySampleQuery)
	}

	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-1", GenerationID: "gen-1"},
		{ScopeID: "scope-2", GenerationID: "gen-2"},
		{ScopeID: "scope-3", GenerationID: "gen-3"},
		{ScopeID: "scope-4", GenerationID: "gen-4"},
		{ScopeID: "scope-5", GenerationID: "gen-5"},
	}
	stub := &cursorParityStub{allActive: partitions}
	maintainer := &ArgoCDManifestScopeIndexMaintainer{DB: stub, BatchLimit: 10, ParitySampleLimit: 2}

	wantAudited := []int{2, 2, 1, 2}
	for tick, want := range wantAudited {
		rep, err := maintainer.RunOnce(context.Background())
		if err != nil {
			t.Fatalf("tick %d RunOnce: %v", tick+1, err)
		}
		if rep.Audited != want {
			t.Fatalf("tick %d Audited = %d, want %d", tick+1, rep.Audited, want)
		}
	}
	wantCursors := [][3]any{
		{"", "", 2},
		{"scope-2", "gen-2", 2},
		{"scope-4", "gen-4", 2},
		{"", "", 2},
	}
	if !reflect.DeepEqual(stub.cursorCalls, wantCursors) {
		t.Fatalf("cursorCalls = %#v, want %#v", stub.cursorCalls, wantCursors)
	}
	wantBatches := [][]ScopeGenerationPartition{
		partitions[0:2],
		partitions[2:4],
		partitions[4:5],
		partitions[0:2],
	}
	if !reflect.DeepEqual(stub.parityAudits, wantBatches) {
		t.Fatalf("parityAudits = %#v, want %#v", stub.parityAudits, wantBatches)
	}

	// Exact multiple of limit (4 partitions, limit 2): tick 3 returns 0 rows and wraps cleanly.
	stubExact := &cursorParityStub{allActive: partitions[:4]}
	mExact := &ArgoCDManifestScopeIndexMaintainer{DB: stubExact, BatchLimit: 10, ParitySampleLimit: 2}
	for tick, want := range []int{2, 2, 0, 2} {
		rep, err := mExact.RunOnce(context.Background())
		if err != nil || rep.Audited != want {
			t.Fatalf("exact tick %d = (%+v, %v), want audited=%d", tick+1, rep, err, want)
		}
	}
	wantExactCursors := [][3]any{
		{"", "", 2},
		{"scope-2", "gen-2", 2},
		{"scope-4", "gen-4", 2},
		{"", "", 2},
	}
	if !reflect.DeepEqual(stubExact.cursorCalls, wantExactCursors) {
		t.Fatalf("exact cursorCalls = %#v, want %#v", stubExact.cursorCalls, wantExactCursors)
	}
}

type parityBoundedTxStub struct {
	parent       *parityBeginnerStub
	execs        []string
	deadlinesSet []bool
	rolledBack   bool
}

func (tx *parityBoundedTxStub) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	tx.execs = append(tx.execs, query)
	_, hasDeadline := ctx.Deadline()
	tx.deadlinesSet = append(tx.deadlinesSet, hasDeadline)
	return stubRowsAffected(0), nil
}

func (tx *parityBoundedTxStub) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	_, hasDeadline := ctx.Deadline()
	tx.deadlinesSet = append(tx.deadlinesSet, hasDeadline)
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *parityBoundedTxStub) Commit() error   { return nil }
func (tx *parityBoundedTxStub) Rollback() error { tx.rolledBack = true; return nil }

type parityBeginnerStub struct {
	cursorParityStub
	tx *parityBoundedTxStub
}

func (b *parityBeginnerStub) Begin(_ context.Context) (db.Transaction, error) {
	b.tx = &parityBoundedTxStub{parent: b}
	return b.tx, nil
}

func TestArgoCDManifestScopeIndexMaintainerLeadershipAndParityTimeout(t *testing.T) {
	t.Parallel()

	t.Run("contended_replica_skips_pass", func(t *testing.T) {
		stub := &cursorParityStub{allActive: []ScopeGenerationPartition{{ScopeID: "scope-1", GenerationID: "gen-1"}}}
		maintainer := &ArgoCDManifestScopeIndexMaintainer{
			DB: stub,
			TryLeadership: func(_ context.Context, _ func(context.Context, db.ExecQueryer) error) (bool, error) {
				return false, nil
			},
		}
		rep, err := maintainer.RunOnce(context.Background())
		if err != nil || rep.Backfilled != 0 || rep.Audited != 0 {
			t.Fatalf("contended RunOnce = (%+v, %v), want zero report and nil error", rep, err)
		}
		if len(stub.cursorCalls) != 0 || len(stub.parityAudits) != 0 {
			t.Fatalf("contended replica executed queries: cursors=%d audits=%d", len(stub.cursorCalls), len(stub.parityAudits))
		}
	})

	t.Run("elected_replica_uses_session_db_and_read_only_statement_timeout_tx", func(t *testing.T) {
		sessionDB := &parityBeginnerStub{
			cursorParityStub: cursorParityStub{
				allActive: []ScopeGenerationPartition{{ScopeID: "scope-1", GenerationID: "gen-1"}},
			},
		}
		maintainer := &ArgoCDManifestScopeIndexMaintainer{
			ParitySampleLimit: 4,
			ParityTimeout:     5 * time.Second,
			TryLeadership: func(ctx context.Context, fn func(context.Context, db.ExecQueryer) error) (bool, error) {
				return true, fn(ctx, sessionDB)
			},
		}
		rep, err := maintainer.RunOnce(context.Background())
		if err != nil || rep.Audited != 1 {
			t.Fatalf("elected RunOnce = (%+v, %v), want audited=1 err=nil", rep, err)
		}
		if sessionDB.tx == nil || !sessionDB.tx.rolledBack {
			t.Fatalf("expected read-only parity transaction to open and roll back cleanly")
		}
		wantExecs := []string{"SET TRANSACTION READ ONLY", "SET LOCAL statement_timeout = '5000'"}
		if !reflect.DeepEqual(sessionDB.tx.execs, wantExecs) {
			t.Fatalf("parity tx execs = %q, want %q", sessionDB.tx.execs, wantExecs)
		}
		for i, hasDeadline := range sessionDB.tx.deadlinesSet {
			if !hasDeadline {
				t.Fatalf("parity tx call %d missing bounded context deadline", i)
			}
		}
	})
}

func TestArgoCDGeneratorConfigAndBackfillQueryShapes(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"base":   ListArgoCDGeneratorConfigFactRecordsQuery,
		"first":  ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"cursor": ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	} {
		for _, want := range []string{
			"JOIN LATERAL (",
			"FROM argocd_manifest_scope_index AS scope_idx",
			"WHERE indexed.has_generator_config",
		} {
			if !strings.Contains(query, want) {
				t.Fatalf("argocd config %s query missing %q:\n%s", name, want, query)
			}
		}
		for _, forbid := range []string{
			"LEFT JOIN LATERAL (",
			"COALESCE(scope_idx.has_generator_config, TRUE)",
		} {
			if strings.Contains(query, forbid) {
				t.Fatalf("argocd config %s query must not contain Stage 1 fallback %q:\n%s", name, forbid, query)
			}
		}
	}
	for _, want := range []string{"AS index_hits", "AS unindexed", "FROM argocd_manifest_scope_index AS scope_idx"} {
		if !strings.Contains(LookupArgoCDGeneratorConfigScopeIndexCountsQuery, want) {
			t.Fatalf("LookupArgoCDGeneratorConfigScopeIndexCountsQuery missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(LookupArgoCDGeneratorConfigScopeIndexCountsQuery), "fact_records") {
		t.Fatalf("LookupArgoCDGeneratorConfigScopeIndexCountsQuery must never touch fact_records")
	}
	for _, want := range []string{
		"FOR NO KEY UPDATE OF g SKIP LOCKED",
		"argocd_manifest_scope_index.has_argocd_manifest OR EXCLUDED.has_argocd_manifest",
		"argocd_manifest_scope_index.has_generator_config OR EXCLUDED.has_generator_config",
	} {
		if !strings.Contains(BackfillArgoCDManifestScopeIndexBatchQuery, want) {
			t.Fatalf("BackfillArgoCDManifestScopeIndexBatchQuery missing %q", want)
		}
	}
}

func TestArgoCDGeneratorConfigDomainFamilyPruningAndDrift(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"content", "file"} {
		fam, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if fam != "code" {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want code", kind, fam)
		}
	}
	const predicate = "AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)"
	for name, query := range map[string]string{
		"unpaged":    ListArgoCDGeneratorConfigFactRecordsQuery,
		"first_page": ListArgoCDGeneratorConfigFactRecordsFirstPageQuery,
		"cursor":     ListArgoCDGeneratorConfigFactRecordsCursorPageQuery,
	} {
		if !strings.Contains(query, predicate) {
			t.Fatalf("argocd config %s query missing %q:\n%s", name, predicate, query)
		}
	}
}
