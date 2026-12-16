// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
)

// covGrantManifestPath is the coreserve manifest source, read by AST
// extraction (go/coreserve is a nested module this module cannot import,
// as in mutation shapes_test.go). Extraction fails closed on non-literal
// forms, so roles are built from SecurityFindingsCoverageReadGrants
// itself, never from a hand-copied column list.
const covGrantManifestPath = "../../coreserve/security_findings_coverage.go"

// covGrantRow is one extracted manifest row (local type: the admin
// mutation package imports this package, so its Grant type would cycle).
type covGrantRow struct {
	Kind      string
	Schema    string
	Table     string
	Privilege string
	Columns   []string
}

// covGrantManifest extracts SecurityFindingsCoverageReadGrants from the
// coreserve source as covGrantRow rows.
func covGrantManifest(t *testing.T) []covGrantRow {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, covGrantManifestPath, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", covGrantManifestPath, err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "SecurityFindingsCoverageReadGrants" {
			continue
		}
		if fn.Body == nil || len(fn.Body.List) != 1 {
			t.Fatalf("%s: manifest body is not a single return", covGrantManifestPath)
		}
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			t.Fatalf("%s: manifest does not return one value", covGrantManifestPath)
		}
		lit, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok {
			t.Fatalf("%s: manifest return is not a slice literal", covGrantManifestPath)
		}
		grants := make([]covGrantRow, 0, len(lit.Elts))
		for i, elt := range lit.Elts {
			grants = append(grants, covGrantParseRow(t, i, elt))
		}
		if len(grants) == 0 {
			t.Fatal("SecurityFindingsCoverageReadGrants extracted empty")
		}
		return grants
	}
	t.Fatalf("SecurityFindingsCoverageReadGrants not found in %s", covGrantManifestPath)
	return nil
}

func covGrantParseRow(t *testing.T, row int, elt ast.Expr) covGrantRow {
	t.Helper()
	lit, ok := elt.(*ast.CompositeLit)
	if !ok {
		t.Fatalf("manifest row %d: expected struct literal, got %T", row, elt)
	}
	var g covGrantRow
	for _, field := range lit.Elts {
		kv, ok := field.(*ast.KeyValueExpr)
		if !ok {
			t.Fatalf("manifest row %d: expected keyed field, got %T", row, field)
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok {
			t.Fatalf("manifest row %d: expected field ident, got %T", row, kv.Key)
		}
		switch key.Name {
		case "Kind":
			g.Kind = covGrantIdent(t, row, "Kind", kv.Value)
		case "Privilege":
			g.Privilege = covGrantIdent(t, row, "Privilege", kv.Value)
		case "Schema":
			g.Schema = covGrantString(t, row, "Schema", kv.Value)
		case "Table":
			g.Table = covGrantString(t, row, "Table", kv.Value)
		case "Columns":
			lst, ok := kv.Value.(*ast.CompositeLit)
			if !ok {
				t.Fatalf("manifest row %d: Columns is not a slice literal", row)
			}
			for _, colExpr := range lst.Elts {
				g.Columns = append(g.Columns, covGrantString(t, row, "Columns", colExpr))
			}
		default:
			t.Fatalf("manifest row %d: unrecognized Grant field %q", row, key.Name)
		}
	}
	return g
}

func covGrantIdent(t *testing.T, row int, label string, expr ast.Expr) string {
	t.Helper()
	id, ok := expr.(*ast.Ident)
	if !ok {
		t.Fatalf("manifest row %d: %s expected ident, got %T", row, label, expr)
	}
	return id.Name
}

func covGrantString(t *testing.T, row int, label string, expr ast.Expr) string {
	t.Helper()
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		t.Fatalf("manifest row %d: %s expected string literal, got %T", row, label, expr)
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil {
		t.Fatalf("manifest row %d: unquote %s: %v", row, label, err)
	}
	return val
}

// covGrantWithout returns a copy of grants with the named columns removed
// (table/column pairs in "table.column" form), dropping any SELECT row
// left with no columns.
func covGrantWithout(grants []covGrantRow, omit map[string]bool) []covGrantRow {
	out := make([]covGrantRow, 0, len(grants))
	for _, g := range grants {
		cols := make([]string, 0, len(g.Columns))
		for _, c := range g.Columns {
			if !omit[g.Table+"."+c] {
				cols = append(cols, c)
			}
		}
		if g.Privilege == "AdminMutationPrivilegeSelect" && len(cols) == 0 {
			continue
		}
		g.Columns = cols
		out = append(out, g)
	}
	return out
}

// covGrantStatement renders one extracted manifest row as a GRANT to
// role. Every identifier is validated against a plain-identifier shape
// before quoting, so extracted literals can never inject SQL.
func covGrantStatement(t *testing.T, g covGrantRow, role, schema string) string {
	t.Helper()
	ident := func(what, value string) string {
		t.Helper()
		if value == "" {
			t.Fatalf("manifest row %+v: empty %s", g, what)
		}
		for i, r := range value {
			if r == '_' || ('a' <= r && r <= 'z') || (i > 0 && '0' <= r && r <= '9') {
				continue
			}
			t.Fatalf("manifest row %+v: %s %q is not a plain identifier", g, what, value)
		}
		return `"` + value + `"`
	}
	switch {
	case g.Kind == "AdminMutationObjectSchema" && g.Privilege == "AdminMutationPrivilegeUsage":
		_ = ident("schema", g.Schema)
		return "GRANT USAGE ON SCHEMA " + ident("schema", schema) + " TO " + ident("role", role)
	case g.Kind == "AdminMutationObjectTable" && g.Privilege == "AdminMutationPrivilegeSelect":
		cols := make([]string, 0, len(g.Columns))
		for _, c := range g.Columns {
			cols = append(cols, ident("column", c))
		}
		if len(cols) == 0 {
			t.Fatalf("manifest row %+v: SELECT row names no columns", g)
		}
		_ = ident("schema", g.Schema)
		return "GRANT SELECT (" + strings.Join(cols, ", ") + ") ON " +
			ident("schema", schema) + "." + ident("table", g.Table) + " TO " + ident("role", role)
	default:
		t.Fatalf("manifest row %+v: unsupported kind/privilege %s/%s", g, g.Kind, g.Privilege)
		return ""
	}
}

// covGrantRandomHex returns n random bytes hex-encoded, mirroring the
// mutation harness's randomHex. Role names are cluster-global, not
// per-database, so every role this proof creates carries a random suffix:
// concurrent runs against the same Postgres cluster must never collide on
// a sequential name (the mutation harness pattern in
// go/internal/core/admin/mutation/harness_test.go).
func covGrantRandomHex(t *testing.T, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("random role suffix: %v", err)
	}
	return hex.EncodeToString(buf)
}

// setupCovGrantRole creates a NOLOGIN role holding exactly grants.
// Grants target current_schema() rather than the manifest's "public":
// the isolated-schema harness puts the tables in its own schema, and
// unqualified table references in the queries resolve there. Cleanup
// revokes the role's privileges and drops what it owns before dropping
// the role itself, and reports every failure instead of discarding it
// (a bare DROP ROLE over a role still holding grants fails with 2BP01
// and silently leaks the cluster-global role).
func setupCovGrantRole(t *testing.T, ctx context.Context, database *sql.DB, role string, grants []covGrantRow) {
	t.Helper()
	var schema string
	if err := database.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatalf("current_schema(): %v", err)
	}
	if _, err := database.ExecContext(ctx, "CREATE ROLE "+role+" NOLOGIN"); err != nil {
		t.Fatalf("create role %s: %v", role, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, stmt := range []string{
			"REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA " + schema + " FROM " + role,
			"REVOKE ALL PRIVILEGES ON SCHEMA " + schema + " FROM " + role,
			"DROP OWNED BY " + role,
			"DROP ROLE " + role,
		} {
			if _, err := database.ExecContext(cleanupCtx, stmt); err != nil {
				t.Errorf("cleanup %s: %v", stmt, err)
			}
		}
	})
	for _, g := range grants {
		stmt := covGrantStatement(t, g, role, schema)
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply %q: %v", stmt, err)
		}
	}
}

type covGrantQuery struct {
	name         string
	sqlText      string
	args         []any
	explainArgs  string
	wantScopeIdx []string
}

func covGrantQueries() []covGrantQuery {
	scope := "aws:100000000001:us-east-1:aws"
	return []covGrantQuery{
		{
			name:    "scoped",
			sqlText: pgseccov.ActiveWarningsScopedSQL,
			args: []any{
				array.StringArray([]string{scope}), "", "",
				pgseccov.MaxScopes + 1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope + 1,
			},
			explainArgs: fmt.Sprintf(`ARRAY['%s'], '', '', %d, %d, %d`,
				scope, pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1),
			wantScopeIdx: []string{"ingestion_scopes_pkey", "ingestion_scopes_source_idx"},
		},
		{
			name:    "by_account",
			sqlText: pgseccov.ActiveWarningsByAccountSQL,
			args: []any{
				"100000000001", "",
				pgseccov.MaxScopes + 1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope + 1,
			},
			explainArgs: fmt.Sprintf(`'100000000001', '', %d, %d, %d`,
				pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1),
			wantScopeIdx: []string{"ingestion_scopes_aws_account_region_idx", "ingestion_scopes_source_idx"},
		},
		{
			name:    "all",
			sqlText: pgseccov.ActiveWarningsAllSQL,
			args: []any{
				"",
				pgseccov.MaxScopes + 1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope + 1,
			},
			explainArgs: fmt.Sprintf(`'', %d, %d, %d`,
				pgseccov.MaxScopes+1, pgseccov.MaxScopes, pgseccov.MaxWarningsPerScope+1),
			wantScopeIdx: []string{"ingestion_scopes_source_idx"},
		},
	}
}

// runCovGrantQuery runs one coverage query in a read-only transaction
// under SET LOCAL ROLE and drains it, returning the row count or the
// query error.
func runCovGrantQuery(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	role string,
	q covGrantQuery,
) (int, error) {
	t.Helper()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("%s begin tx: %v", q.name, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+role); err != nil {
		t.Fatalf("%s set local role %s: %v", q.name, role, err)
	}
	rows, err := tx.QueryContext(ctx, q.sqlText, q.args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var scopeID, accountID, region, serviceKind, warningKind string
		var effect, errorCode, operation, stream string
		var truncated bool
		if err := rows.Scan(&scopeID, &accountID, &region, &serviceKind, &warningKind,
			&effect, &errorCode, &operation, &stream, &truncated); err != nil {
			return count, fmt.Errorf("scan %s row: %w", q.name, err)
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	return count, nil
}

// explainCovGrantQuery runs EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) for
// one coverage query under SET LOCAL ROLE, mirroring
// explainFindingsCovPlan but inside the restricted transaction.
func explainCovGrantQuery(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	role string,
	q covGrantQuery,
) findingsCovExplainResult {
	t.Helper()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("%s begin tx: %v", q.name, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+role); err != nil {
		t.Fatalf("%s set local role %s: %v", q.name, role, err)
	}
	stmtName := "cov_grant_" + q.name
	if _, err := tx.ExecContext(ctx, "PREPARE "+stmtName+" AS "+q.sqlText); err != nil {
		t.Fatalf("PREPARE %s under %s: %v", stmtName, role, err)
	}
	var raw string
	if err := tx.QueryRowContext(ctx,
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE "+stmtName+"("+q.explainArgs+")",
	).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s under %s: %v", stmtName, role, err)
	}
	var payload []struct {
		Plan          findingsCovExplainNode `json:"Plan"`
		PlanningTime  float64                `json:"Planning Time"`
		ExecutionTime float64                `json:"Execution Time"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("decode EXPLAIN JSON for %s: err=%v raw=%s", q.name, err, raw)
	}
	return findingsCovExplainResult{
		Plan:          payload[0].Plan,
		PlanningTime:  payload[0].PlanningTime,
		ExecutionTime: payload[0].ExecutionTime,
		RawJSON:       raw,
	}
}

func assertCovGrant42501(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: query succeeded under restricted role; want SQLSTATE 42501", label)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("%s: error = %v (%T); want SQLSTATE 42501 permission denied", label, err, err)
	}
}

// TestSecurityFindingsCoverageWarningsRestrictedRoleLive proves the
// coverage queries under a role holding only the
// SecurityFindingsCoverageReadGrants columns (#12851): the pre-fix
// impactread set and any single-column omission fail with 42501; the
// full manifest runs and keeps the index-backed plans.
func TestSecurityFindingsCoverageWarningsRestrictedRoleLive(t *testing.T) {
	ctx, database := openFindingsCoverageLiveDB(t)
	exec := func(q string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Non-AWS scopes dilute the aws selectivity so the source index
	// stays the planner's choice for the unfiltered query, as in the
	// sibling EXPLAIN proof corpus.
	exec(`
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		SELECT 'git:repo-' || i, 'repository', 'git', 'repo-' || i, 'git', 'p0',
			now(), now(), 'active', 'gen-git-' || i, '{}'::jsonb
		FROM generate_series(1, 200) AS i
	`)
	exec(`
		INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, active_generation_id, payload)
		SELECT 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws', 'account', 'aws',
			'10000000' || lpad(i::text, 4, '0'), 'aws', 'p' || (i % 4),
			now(), now(), 'active', 'gen-aws-' || i, '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec(`
		INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'gen-aws-' || i, 'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'scheduled', now(), now(), 'active', '{}'::jsonb
		FROM generate_series(1, 40) AS i
	`)
	exec(`
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT 'fact-covgrant-' || i || '-' || f,
			'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_resource', 'sfk-covgrant-' || i || '-' || f,
			'aws', 'src-covgrant-' || i || '-' || f, now(), now(), FALSE, '{}'::jsonb, fact_domain_family('aws_resource')
		FROM generate_series(1, 40) AS i
		CROSS JOIN generate_series(1, 250) AS f
	`)
	exec(`
		INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
			source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
		SELECT 'warn-covgrant-' || i,
			'aws:10000000' || lpad(i::text, 4, '0') || ':us-east-1:aws',
			'gen-aws-' || i, 'aws_warning', 'w-covgrant-' || i,
			'aws', 'w-covgrant-' || i, now(), now(), FALSE,
			jsonb_build_object('account_id', '10000000' || lpad(i::text, 4, '0'), 'region', 'us-east-1',
				'service_kind', CASE WHEN i = 1 THEN 'securityhub' ELSE 'inspector2' END, 'warning_kind', 'loader_failed',
				'attributes', CASE WHEN i = 1
					THEN jsonb_build_object('effect', 'loader-failed', 'error_code', 'ClaimBudgetExhausted', 'operation', 'Load')
					ELSE jsonb_build_object('effect', 'inspector2-findings-cap-truncated', 'operation', 'ListFindings', 'finding_limit', 500)
				END), fact_domain_family('aws_warning')
		FROM generate_series(1, 8) AS i
	`)
	exec(`VACUUM ANALYZE ingestion_scopes, scope_generations, fact_records`)

	manifest := covGrantManifest(t)
	queries := covGrantQueries()
	// Roles are cluster-global: a sequential name collides with a
	// concurrent run on the same Postgres cluster, so every role gets a
	// random hex suffix (mirrors the mutation harness createRole).
	nextRole := func() string {
		return "eshu_cov_grant_proof_" + covGrantRandomHex(t, 6)
	}

	t.Run("pre-fix impactread columns fail 42501", func(t *testing.T) {
		// The exact pre-fix (v0.9.22) eshu_api_impact_read census: the
		// manifest minus source_system, status, and observed_at, plus
		// the payload/scope columns the impact role held that the
		// coverage queries never name.
		prefix := covGrantWithout(manifest, map[string]bool{
			"ingestion_scopes.source_system": true,
			"ingestion_scopes.status":        true,
			"fact_records.observed_at":       true,
		})
		for i := range prefix {
			if prefix[i].Table == "ingestion_scopes" && prefix[i].Privilege == "AdminMutationPrivilegeSelect" {
				prefix[i].Columns = append(prefix[i].Columns,
					"payload", "scope_kind", "source_key")
			}
		}
		role := nextRole()
		setupCovGrantRole(t, ctx, database, role, prefix)
		for _, q := range queries {
			_, err := runCovGrantQuery(t, ctx, database, role, q)
			assertCovGrant42501(t, "pre-fix "+q.name, err)
		}
	})

	t.Run("manifest grants succeed with index plans", func(t *testing.T) {
		role := nextRole()
		setupCovGrantRole(t, ctx, database, role, manifest)
		for _, q := range queries {
			count, err := runCovGrantQuery(t, ctx, database, role, q)
			if err != nil {
				t.Fatalf("manifest %s under %s: %v", q.name, role, err)
			}
			if count == 0 {
				t.Errorf("manifest %s returned no rows under %s", q.name, role)
			}
			res := explainCovGrantQuery(t, ctx, database, role, q)
			assertFindingsCovExplainIndexed(t, res, "ActiveWarnings "+q.name+" under restricted role", q.wantScopeIdx)
		}
	})

	t.Run("omitting any single manifest column fails 42501", func(t *testing.T) {
		for _, g := range manifest {
			for _, col := range g.Columns {
				omit := map[string]bool{g.Table + "." + col: true}
				role := nextRole()
				setupCovGrantRole(t, ctx, database, role, covGrantWithout(manifest, omit))
				for _, q := range queries {
					_, err := runCovGrantQuery(t, ctx, database, role, q)
					assertCovGrant42501(t, "omit "+g.Table+"."+col+" "+q.name, err)
				}
			}
		}
	})
}
