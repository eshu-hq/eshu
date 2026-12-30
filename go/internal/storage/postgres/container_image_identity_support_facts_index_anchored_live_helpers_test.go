// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	identitySupportFactsProductionFn = "container_image_identity_current_support_facts_for"
	identitySupportFactsOracle262Fn  = "container_image_identity_current_support_facts_for_262_oracle"
)

// identitySupportOracle262SQL is the frozen pre-squash migration 262
// support-facts function: the legacy oracle the anchored proof diffs
// production against. The v1 baseline carries only the post-424 body.
//
//go:embed testdata/262_container_image_identity_current_support_facts_for.sql
var identitySupportOracle262SQL string

type identitySupportQueryArgs struct {
	digests             []string
	imageRefs           []string
	repositoryIDs       []string
	sourceRepositoryIDs []string
	scopeIDs            []string
	afterFactID         *string
	resultLimit         *int
	// Raw SQL array expressions (optional overrides for NULL arrays or NULL elements).
	rawDigests             string
	rawImageRefs           string
	rawRepositoryIDs       string
	rawSourceRepositoryIDs string
	rawScopeIDs            string
}

func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }

func identitySupportProofDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	}
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN or ESHU_POSTGRES_TEST_DSN to run #12151 support-facts live proofs")
	}
	return dsn
}

func openIdentitySupportIndexAnchoredLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := identitySupportProofDSN(t)
	database := postgresproof.OpenIsolatedSchema(t, dsn, prefix, applyIdentitySupportIndexAnchoredSchema)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

func applyIdentitySupportIndexAnchoredSchema(ctx context.Context, database *sql.DB) error {
	if err := execBaselineForTest(ctx, database); err != nil {
		return fmt.Errorf("apply v1 baseline: %w", err)
	}
	// Install the 262 oracle: the frozen pre-squash support-facts function
	// under the oracle name, so the anchored proof can diff the production
	// function against its pre-boundary oracle on the same data.
	const hdr = "CREATE OR REPLACE FUNCTION " + identitySupportFactsProductionFn + "("
	if !strings.Contains(identitySupportOracle262SQL, hdr) {
		return fmt.Errorf("262 oracle missing expected function header %q", hdr)
	}
	oracleSQL := strings.Replace(identitySupportOracle262SQL,
		hdr,
		"CREATE OR REPLACE FUNCTION "+identitySupportFactsOracle262Fn+"(",
		1,
	)
	if _, err := database.ExecContext(ctx, oracleSQL); err != nil {
		return fmt.Errorf("install 262 oracle: %w", err)
	}
	return nil
}

func sqlTextArrayLiteral(values []string) string {
	if len(values) == 0 {
		return "ARRAY[]::text[]"
	}
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return "ARRAY[" + strings.Join(quoted, ",") + "]::text[]"
}

func sqlNullableTextArrayExpr(values []string, raw string) string {
	if raw != "" {
		return raw
	}
	return sqlTextArrayLiteral(values)
}

func sqlNullableTextExpr(v *string) string {
	if v == nil {
		return "NULL::text"
	}
	return "'" + strings.ReplaceAll(*v, "'", "''") + "'::text"
}

func sqlNullableIntExpr(v *int) string {
	if v == nil {
		return "NULL::integer"
	}
	return fmt.Sprintf("%d::integer", *v)
}

func formatSupportFactsCallSQL(fnName string, args identitySupportQueryArgs) string {
	return fmt.Sprintf(
		`SELECT * FROM %s(%s, %s, %s, %s, %s, %s, %s)`,
		fnName,
		sqlNullableTextArrayExpr(args.digests, args.rawDigests),
		sqlNullableTextArrayExpr(args.imageRefs, args.rawImageRefs),
		sqlNullableTextArrayExpr(args.repositoryIDs, args.rawRepositoryIDs),
		sqlNullableTextArrayExpr(args.sourceRepositoryIDs, args.rawSourceRepositoryIDs),
		sqlNullableTextArrayExpr(args.scopeIDs, args.rawScopeIDs),
		sqlNullableTextExpr(args.afterFactID),
		sqlNullableIntExpr(args.resultLimit),
	)
}

type identitySupportRow struct {
	factID           string
	scopeID          string
	generationID     string
	factKind         string
	stableFactKey    string
	schemaVersion    string
	collectorKind    string
	fencingToken     int64
	sourceConfidence string
	sourceSystem     string
	sourceFactKey    string
	sourceURI        string
	sourceRecordID   string
	observedAt       time.Time
	isTombstone      bool
	payloadJSON      string
}

func querySupportFactsRows(t *testing.T, ctx context.Context, db *sql.DB, fnName string, args identitySupportQueryArgs) []identitySupportRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, formatSupportFactsCallSQL(fnName, args))
	if err != nil {
		t.Fatalf("query %s: %v", fnName, err)
	}
	defer func() { _ = rows.Close() }()
	var out []identitySupportRow
	for rows.Next() {
		var r identitySupportRow
		if err := rows.Scan(
			&r.factID,
			&r.scopeID,
			&r.generationID,
			&r.factKind,
			&r.stableFactKey,
			&r.schemaVersion,
			&r.collectorKind,
			&r.fencingToken,
			&r.sourceConfidence,
			&r.sourceSystem,
			&r.sourceFactKey,
			&r.sourceURI,
			&r.sourceRecordID,
			&r.observedAt,
			&r.isTombstone,
			&r.payloadJSON,
		); err != nil {
			t.Fatalf("scan %s row: %v", fnName, err)
		}
		r.observedAt = r.observedAt.UTC()
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s rows: %v", fnName, err)
	}
	return out
}

func assertSupportFactsParityWith262(t *testing.T, ctx context.Context, db *sql.DB, label string, args identitySupportQueryArgs) []identitySupportRow {
	t.Helper()
	prodSQL := formatSupportFactsCallSQL(identitySupportFactsProductionFn, args)
	oracleSQL := formatSupportFactsCallSQL(identitySupportFactsOracle262Fn, args)

	var prodMinusOracle, oracleMinusProd int
	if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) AS d", prodSQL, oracleSQL)).Scan(&prodMinusOracle); err != nil {
		t.Fatalf("%s: prod EXCEPT ALL oracle: %v", label, err)
	}
	if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM ((%s) EXCEPT ALL (%s)) AS d", oracleSQL, prodSQL)).Scan(&oracleMinusProd); err != nil {
		t.Fatalf("%s: oracle EXCEPT ALL prod: %v", label, err)
	}
	if prodMinusOracle != 0 || oracleMinusProd != 0 {
		t.Fatalf("%s: EXCEPT ALL mismatch prod-oracle=%d oracle-prod=%d", label, prodMinusOracle, oracleMinusProd)
	}

	got := querySupportFactsRows(t, ctx, db, identitySupportFactsProductionFn, args)
	want := querySupportFactsRows(t, ctx, db, identitySupportFactsOracle262Fn, args)
	if len(got) != len(want) {
		t.Fatalf("%s: row count = %d, oracle = %d", label, len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s: row[%d] mismatch:\n got: %+v\nwant: %+v", label, i, got[i], want[i])
		}
	}
	return got
}

type identitySupportPlanNode struct {
	NodeType           string                    `json:"Node Type"`
	RelationName       string                    `json:"Relation Name"`
	Alias              string                    `json:"Alias"`
	IndexName          string                    `json:"Index Name"`
	CTEName            string                    `json:"CTE Name"`
	SubplanName        string                    `json:"Subplan Name"`
	ParentRelationship string                    `json:"Parent Relationship"`
	ActualLoops        float64                   `json:"Actual Loops"`
	ActualRows         float64                   `json:"Actual Rows"`
	HeapFetches        int64                     `json:"Heap Fetches"`
	SharedHitBlocks    int64                     `json:"Shared Hit Blocks"`
	SharedReadBlocks   int64                     `json:"Shared Read Blocks"`
	Plans              []identitySupportPlanNode `json:"Plans"`
}

func (n identitySupportPlanNode) walk(visit func(identitySupportPlanNode)) {
	visit(n)
	for _, child := range n.Plans {
		child.walk(visit)
	}
}

func (n identitySupportPlanNode) findSubplan(name string) (identitySupportPlanNode, bool) {
	var found identitySupportPlanNode
	var ok bool
	n.walk(func(node identitySupportPlanNode) {
		if !ok && node.SubplanName == name {
			found = node
			ok = true
		}
	})
	return found, ok
}

type identitySupportExplainResult struct {
	root          identitySupportPlanNode
	rawJSON       string
	execTimeMS    float64
	sharedBuffers int64
}

func explainPreparedSupportFacts(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	mode string,
	fnName string,
	args identitySupportQueryArgs,
) identitySupportExplainResult {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "RESET ALL")
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("SET plan_cache_mode = %s: %v", mode, err)
	}
	const stmtName = "identity_support_facts_plan_guard"
	prepareSQL := fmt.Sprintf(
		"PREPARE %s (text[], text[], text[], text[], text[], text, integer) AS SELECT * FROM %s($1, $2, $3, $4, $5, $6, $7)",
		stmtName, fnName,
	)
	if _, err := conn.ExecContext(ctx, prepareSQL); err != nil {
		t.Fatalf("PREPARE %s (%s): %v", fnName, mode, err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName) }()

	execSQL := fmt.Sprintf(
		"EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s, %s, %s, %s, %s, %s, %s)",
		stmtName,
		sqlNullableTextArrayExpr(args.digests, args.rawDigests),
		sqlNullableTextArrayExpr(args.imageRefs, args.rawImageRefs),
		sqlNullableTextArrayExpr(args.repositoryIDs, args.rawRepositoryIDs),
		sqlNullableTextArrayExpr(args.sourceRepositoryIDs, args.rawSourceRepositoryIDs),
		sqlNullableTextArrayExpr(args.scopeIDs, args.rawScopeIDs),
		sqlNullableTextExpr(args.afterFactID),
		sqlNullableIntExpr(args.resultLimit),
	)
	var raw []byte
	if err := conn.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		t.Fatalf("EXPLAIN %s (%s): %v", fnName, mode, err)
	}
	var docs []struct {
		Plan          identitySupportPlanNode `json:"Plan"`
		ExecutionTime float64                 `json:"Execution Time"`
	}
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("unmarshal EXPLAIN JSON: err=%v len=%d", err, len(docs))
	}
	return identitySupportExplainResult{
		root:          docs[0].Plan,
		rawJSON:       string(raw),
		execTimeMS:    docs[0].ExecutionTime,
		sharedBuffers: docs[0].Plan.SharedHitBlocks + docs[0].Plan.SharedReadBlocks,
	}
}

func seedIdentitySupportParityCorpus(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("seed parity corpus: %v\nSQL:\n%s", err, q)
		}
	}
	seedScope := func(scopeID, activeGen, genStatus string, extraGens ...struct{ id, status string }) {
		t.Helper()
		exec(`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status, payload
		) VALUES ($1, 'repository', 'git', $1, 'git', $1, '2026-08-01T12:00:00Z', '2026-08-01T12:00:00Z', 'active', '{}'::jsonb)`, scopeID)
		if activeGen != "" {
			exec(`INSERT INTO scope_generations (
				generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
			) VALUES ($1, $2, 'test', '2026-08-01T12:00:00Z', '2026-08-01T12:00:00Z', $3, '{}'::jsonb)`, activeGen, scopeID, genStatus)
			exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, activeGen)
		}
		for _, g := range extraGens {
			exec(`INSERT INTO scope_generations (
				generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload
			) VALUES ($1, $2, 'test', '2026-08-01T11:00:00Z', '2026-08-01T11:00:00Z', $3, '{}'::jsonb)`, g.id, scopeID, g.status)
		}
	}
	type v3Row struct {
		digest, supportTag, imageRef, repoID string
		srcRepos                             []string
	}
	activateV3Set := func(scopeID, setTag string, rows []v3Row) {
		t.Helper()
		exec(`INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
			VALUES (sha256(convert_to($2, 'UTF8')), $1, sha256(convert_to('hash:' || $2, 'UTF8')), $3)`,
			scopeID, setTag, len(rows))
		for _, r := range rows {
			exec(`INSERT INTO container_image_identity_supports (
				set_id, digest, support_id, image_ref, repository_id, outcome,
				identity_strength, source_revision, source_revision_provenance, reason,
				canonical_writes, source_repository_ids, build_provenance_repository_ids,
				base_image_for_repository_ids, workload_ids, service_ids, source_layers,
				evidence_fact_ids, missing_evidence
			) VALUES (
				sha256(convert_to($1, 'UTF8')), $2, sha256(convert_to($3, 'UTF8')), $4, $5,
				'exact_digest', 'explicit_digest', 'abc123', 'git_commit', 'matched',
				2, $6::text[], ARRAY['repo:build']::text[], ARRAY['repo:base']::text[],
				ARRAY['wl:1']::text[], ARRAY['svc:1']::text[], ARRAY['observed_resource']::text[],
				ARRAY['ev:1']::text[], '{}'::text[]
			)`, setTag, r.digest, r.supportTag, r.imageRef, r.repoID, r.srcRepos)
		}
		exec(`UPDATE container_image_identity_scope_state
			SET active_set_id = sha256(convert_to($2, 'UTF8')),
			    last_set_id = sha256(convert_to($2, 'UTF8')),
			    last_set_hash = sha256(convert_to('hash:' || $2, 'UTF8')),
			    source_system = 'git', collector_kind = 'git', source_confidence = 'inferred',
			    source_fact_key = 'intent:' || $2, cause = 'test',
			    observed_at = '2026-08-01T12:00:00Z', ingested_at = '2026-08-01T12:00:00Z',
			    fencing_token = 7
			WHERE scope_id = $1`, scopeID, setTag)
	}

	const (
		d1 = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		d2 = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
		d3 = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
	)

	// Prefix-collision & multi-byte UTF-8 active v3 scopes + multi-arm overlap row.
	seedScope("repo:a", "gen:repo:a", "active")
	activateV3Set("repo:a", "set:repo:a", []v3Row{
		{d1, "sup-a-1", "reg.example/app:1", "repo:a", []string{"repo:a", "repo:shared"}},
		{d1, "sup-a-2", "reg.example/app:2", "repo:other", []string{"repo:src-only"}},
		{d2, "sup-a-3", "reg.example/web:1", "repo:web", []string{"repo:web"}},
	})
	// Orphaned (inactive) support set on repo:a — must never be returned.
	exec(`INSERT INTO container_image_identity_support_sets (set_id, scope_id, content_hash, support_count)
		VALUES (sha256(convert_to('set:repo:a:orphan', 'UTF8')), 'repo:a', sha256(convert_to('hash:orphan', 'UTF8')), 1)`)
	exec(`INSERT INTO container_image_identity_supports (
		set_id, digest, support_id, image_ref, repository_id, outcome, source_repository_ids
	) VALUES (
		sha256(convert_to('set:repo:a:orphan', 'UTF8')), $1, sha256(convert_to('sup-orphan', 'UTF8')),
		'reg.example/orphan:1', 'repo:a', 'exact_digest', ARRAY['repo:a', 'repo:shared']::text[]
	)`, d1)

	seedScope("repo:aa", "gen:repo:aa", "active")
	activateV3Set("repo:aa", "set:repo:aa", []v3Row{
		{d1, "sup-aa-1", "reg.example/app:1", "repo:aa", []string{"repo:shared"}},
		{d3, "sup-aa-2", "reg.example/api:1", "repo:api", []string{"repo:api"}},
	})

	seedScope("repo:a\u00e9", "gen:repo:ae", "active")
	activateV3Set("repo:a\u00e9", "set:repo:ae", []v3Row{
		{d2, "sup-ae-1", "reg.example/utf8:1", "repo:utf8", []string{"repo:shared"}},
	})

	// Derived v3 scope — must be excluded.
	seedScope("image://derived/sha256:v3", "gen:derived:v3", "active")
	activateV3Set("image://derived/sha256:v3", "set:derived:v3", []v3Row{
		{d1, "sup-derived-v3", "reg.example/app:1", "repo:a", []string{"repo:a", "repo:shared"}},
	})

	// Inactive generation (status='superseded') v3 scope — must be excluded.
	seedScope("repo:inactive-gen", "gen:inactive", "superseded")
	activateV3Set("repo:inactive-gen", "set:inactive", []v3Row{
		{d1, "sup-inactive", "reg.example/app:1", "repo:a", []string{"repo:a"}},
	})

	// Mismatched ingestion_scopes.active_generation_id vs scope_state — must be excluded.
	seedScope("repo:mismatched", "gen:mismatched:1", "active", struct{ id, status string }{"gen:mismatched:2", "pending"})
	activateV3Set("repo:mismatched", "set:mismatched", []v3Row{
		{d1, "sup-mismatched", "reg.example/app:1", "repo:a", []string{"repo:a"}},
	})
	exec(`UPDATE container_image_identity_scope_state SET active_generation_id = 'gen:mismatched:2' WHERE scope_id = 'repo:mismatched'`)

	// Active legacy scope (active_set_id IS NULL) interleaved alphabetically between repo:a and repo:aa!
	seedScope("repo:ab-legacy", "gen:legacy:ab", "active", struct{ id, status string }{"gen:legacy:ab:sup", "superseded"})
	exec(`INSERT INTO fact_records (
		fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES
		('legacy:ab:1', 'repo:ab-legacy', 'gen:legacy:ab', 'reducer_container_image_identity', 'sfk:ab:1',
		 'git', 'intent:legacy:1', '2026-08-01T12:00:00Z', '2026-08-01T12:00:00Z', FALSE,
		 jsonb_build_object('digest', $1::text, 'image_ref', 'reg.example/app:1', 'repository_id', 'repo:a',
		   'outcome', 'exact_digest', 'identity_strength', 'digest', 'canonical_writes', 1,
		   'source_repository_ids', jsonb_build_array('repo:shared', 'repo:ab-legacy')), fact_domain_family('reducer_container_image_identity')),
		('legacy:ab:tomb', 'repo:ab-legacy', 'gen:legacy:ab', 'reducer_container_image_identity', 'sfk:ab:tomb',
		 'git', 'intent:legacy:tomb', '2026-08-01T12:00:00Z', '2026-08-01T12:00:00Z', TRUE,
		 jsonb_build_object('digest', $1::text, 'image_ref', 'reg.example/app:1', 'repository_id', 'repo:a'), fact_domain_family('reducer_container_image_identity'))`,
		d1)
	exec(`INSERT INTO fact_records (
		fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES (
		'legacy:ab:sup', 'repo:ab-legacy', 'gen:legacy:ab:sup', 'reducer_container_image_identity', 'sfk:ab:sup',
		'git', 'intent:legacy:sup', '2026-08-01T11:00:00Z', '2026-08-01T11:00:00Z', FALSE,
		jsonb_build_object('digest', $1::text, 'image_ref', 'reg.example/sup:1', 'repository_id', 'repo:a'), fact_domain_family('reducer_container_image_identity'))`, d2)

	// Derived legacy scope — must be excluded.
	seedScope("image://derived/sha256:legacy", "gen:derived:legacy", "active")
	exec(`INSERT INTO fact_records (
		fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
		source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family) VALUES (
		'legacy:derived:1', 'image://derived/sha256:legacy', 'gen:derived:legacy',
		'reducer_container_image_identity', 'sfk:derived:1',
		'git', 'intent:derived', '2026-08-01T12:00:00Z', '2026-08-01T12:00:00Z', FALSE,
		jsonb_build_object('digest', $1::text, 'image_ref', 'reg.example/app:1', 'repository_id', 'repo:a',
		  'source_repository_ids', jsonb_build_array('repo:shared')), fact_domain_family('reducer_container_image_identity'))`, d1)
}
