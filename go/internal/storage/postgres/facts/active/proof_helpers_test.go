// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	semanticstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/facts"

	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu-sdk/parsercontract/manifest/composer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"

	factoverlay "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// proof_helpers_test.go holds copies of root/leaf test-harness
// helpers the relocated facts_active proofs share.

func boundList(t *testing.T, call supplyChainImpactRoutedCall, param factimpact.Param) []string {
	t.Helper()
	for _, branch := range factimpact.Branches() {
		if branch.Name != call.Label {
			continue
		}
		for i, bound := range branch.Params {
			if bound == param {
				list, _ := call.Args[i].([]string)
				return list
			}
		}
		t.Fatalf("branch %s binds no param %d", branch.Name, param)
	}
	t.Fatalf("no catalog branch named %s", call.Label)
	return nil
}

const (
	listActivePackageManifestDependencyFactsQuery        = factoverlay.ListActivePackageManifestDependencyFactsQuery
	listActiveRepositoryManifestDependencyFactsQuery     = factoverlay.ListActiveRepositoryManifestDependencyFactsQuery
	listActivePackageManifestDependencyFactsWithSBTQuery = factoverlay.ListActivePackageManifestDependencyFactsWithSBTQuery

	codeCallSymbolDefinitionFactsSelect          = active.CodeCallSymbolDefinitionFactsSelect
	codeCallSymbolDefinitionFactsMatch           = active.CodeCallSymbolDefinitionFactsMatch
	codeCallSymbolDeltaOverlayScopeParam         = active.CodeCallSymbolDeltaOverlayScopeParam
	codeCallAnchoredSymbolDeltaOverlayScopeParam = active.CodeCallAnchoredSymbolDeltaOverlayScopeParam

	listActiveJVMReachabilityFactsQuery   = active.ListActiveJVMReachabilityFactsQuery
	jvmReachabilityDeltaOverlayScopeParam = active.JVMReachabilityDeltaOverlayScopeParam
)

type codeCallSymbolDefinitionLeg struct {
	keys             []string
	baseQuery        string
	producerScopeIDs []string
	// baseScopes accrues the widened base binding width (#10182). It stays
	// nil on the unanchored leg (no scope binding) and on union legs (their
	// width already accrues to the union count).
	baseScopes *int
}

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

func excludeVendoredUnionBaseRows(page []facts.Envelope, keys []string) []facts.Envelope {
	queriedComposer := make(map[string]struct{})
	for _, key := range keys {
		if name := producerstore.PackageName(key); name != "" && composer.ValidPackageName(name) {
			queriedComposer[name] = struct{}{}
		}
	}
	kept := page[:0]
	for _, env := range page {
		if !unionBaseRowIsNpmVendored(env, queriedComposer) {
			kept = append(kept, env)
		}
	}
	return kept
}

func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func factIDs(envelopes []facts.Envelope) []string {
	ids := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		ids = append(ids, envelope.FactID)
	}
	return ids
}

type fakeExecQueryer struct {
	// mu guards every slice in this struct so the fake is safe to use from
	// concurrent ExecContext callers. The ContentWriter's parallel-batch
	// path (content_writer_batch.go) issues concurrent ExecContext calls per
	// upsert batch; the prior unguarded slice appends were racy under -race
	// and produced flaky ordering in tests that index db.execs.
	mu                               sync.Mutex
	execs                            []fakeExecCall
	execErrors                       []error
	execResults                      []sql.Result
	queries                          []fakeQueryCall
	callOrder                        []string
	recordCallOrder                  bool
	queryResponses                   []queueFakeRows
	beginReadOnlyRepeatableReadCalls int
	transactionQueryCalls            int
	transactionExecCalls             int
	transactionCommitCalls           int
	transactionRollbackCalls         int
	beginReadOnlyRepeatableReadErr   error
	transactionCommitErr             error
	transactionRollbackErr           error

	// deferredFactsByScope, when non-nil, routes the per-scope deferred backfill
	// fact query (backfill.ListDeferredScopedRelationshipFactRecordsQuery, issue #3710) to a
	// scope-keyed response instead of the FIFO queryResponses queue. The key is the
	// query's $3 scope_id argument. This keeps deferred-backfill fixtures
	// deterministic now that the load fans out one query per (scope, generation)
	// partition concurrently, so the FIFO order is no longer fixed. A scope absent
	// from the map yields zero rows.
	deferredFactsByScope map[string][][]any

	// stagedActiveGenerations accumulates the (repo_id, scope_id,
	// generation_id) rows this fake served for backfill.ActiveRepositoryGenerationsQuery,
	// so the deferred backfill's per-partition fan-in can re-read a scope's
	// active generation and get the same answer the batches did.
	stagedActiveGenerations [][]any

	// staleFingerprintRows answers the #7230 fingerprint reap's stale-id
	// reads (contentstore.StaleFingerprintEntityIDsSQL, contentstore.StaleFingerprintBandEntityIDsSQL)
	// keyed by query, independent of FIFO order. A query absent from the map
	// yields zero rows: shared fixtures model side tables whose entities all
	// still exist, so the reap reads nothing stale and issues no delete.
	staleFingerprintRows map[string][][]any

	// contentFilePathRows answers the #7447 full-snapshot reap's stored-path
	// read (contentstore.ListContentFilePathsSQL) with one {relative_path} row per stored
	// path, independent of FIFO order. Nil yields zero rows: shared fixtures
	// model a repository with nothing stored.
	contentFilePathRows [][]any

	// heldWorkItemRows answers the #11215 held-work-item probe
	// (reducerqueue.HeldWorkItemsQuery) with one row per colliding id, independent of FIFO
	// order. Nil yields zero rows: a shortfall is then a benign duplicate.
	heldWorkItemRows [][]any
}

var (
	listActiveCodeCallSymbolDefinitionFactsQuery         = active.ListActiveCodeCallSymbolDefinitionFactsQuery
	listAnchoredActiveCodeCallSymbolDefinitionFactsQuery = active.ListAnchoredActiveCodeCallSymbolDefinitionFactsQuery
)

const listFactsByKindPageSize = pgshared.ListFactsByKindPageSize

func openFactCrossBatchFencingSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("fact_fencing_%d", time.Now().UnixNano())

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create fencing schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	// public stays behind the schema so gin_trgm_ops resolves for the
	// baseline's trigram indexes; pg_trgm is installed there once, under
	// the shared lock, instead of landing in this throwaway schema.
	if _, err := db.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	postgresproof.InstallTrigramExtension(ctx, t, db)

	for _, stmt := range append(baselineStatementsForTest(),
		factRecordSchemaSQL,
		`ALTER TABLE fact_records ALTER COLUMN domain_family SET NOT NULL`,
		`ALTER TABLE fact_records DROP CONSTRAINT fact_records_pkey`,
		`ALTER TABLE fact_records ADD PRIMARY KEY (domain_family, fact_id)`,
	) {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("apply fencing schema: %v", err)
		}
	}
	return db, schemaName
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func supplyChainImpactLineDiff(want, got []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "want %d lines, got %d lines\n", len(want), len(got))
	for i := 0; i < max(len(want), len(got)); i++ {
		var w, g string
		if i < len(want) {
			w = want[i]
		}
		if i < len(got) {
			g = got[i]
		}
		if w != g {
			break
		}
	}
	return b.String()
}

func supplyChainImpactProductionRows(
	t *testing.T,
	ctx context.Context,
	recorder *supplyChainImpactRecordingDB,
	filter supplychaincore.SupplyChainImpactFactFilter,
) (supplyChainImpactOracleResult, []supplyChainImpactRecordedStatement) {
	t.Helper()
	recorder.take()
	envelopes, truncated, err := factstore.NewFactStore(recorder).ListActiveSupplyChainImpactFacts(ctx, filter)
	if err != nil {
		t.Fatalf("ListActiveSupplyChainImpactFacts(): %v", err)
	}
	result := supplyChainImpactOracleResult{Truncated: truncated}
	seen := make(map[string]struct{}, len(envelopes))
	for _, envelope := range envelopes {
		if _, duplicate := seen[envelope.FactID]; duplicate {
			t.Fatalf("production loader returned fact %q twice", envelope.FactID)
		}
		seen[envelope.FactID] = struct{}{}
		payload, err := json.Marshal(envelope.Payload)
		if err != nil {
			t.Fatalf("marshal payload for %s: %v", envelope.FactID, err)
		}
		result.Rows = append(result.Rows, supplyChainImpactOracleRow{
			FactID: envelope.FactID, ScopeID: envelope.ScopeID, GenerationID: envelope.GenerationID,
			FactKind: envelope.FactKind, StableFactKey: envelope.StableFactKey, Payload: string(payload),
		})
	}
	return result, recorder.take()
}

type supplyChainImpactRecordedStatement struct {
	Query string
	Args  []any
}

type supplyChainImpactRecordingDB struct {
	postgres.SQLDB
	mu         sync.Mutex
	statements []supplyChainImpactRecordedStatement
}

func supplyChainImpactRetiredOracleArgs(
	filter supplychaincore.SupplyChainImpactFactFilter,
	cursor string,
	cursorIsSuppression bool,
) []any {
	return []any{
		filter.PackageIDs, filter.PURLs, filter.CVEIDs, filter.AdvisoryIDs,
		filter.SubjectDigests, filter.ProductCriteria, filter.DocumentIDs,
		filter.RepositoryIDs, filter.ImageRefs, filter.FileRepositoryIDs,
		cursor, listFactsByKindPageSize,
		active.LowerCleanedStringFilterValues(filter.PackageIDs),
		active.LowerCleanedStringFilterValues(filter.PURLs),
		active.LowerCleanedStringFilterValues(filter.CVEIDs),
		active.LowerCleanedStringFilterValues(filter.SubjectDigests),
		active.LowerCleanedStringFilterValues(filter.RepositoryIDs),
		active.LowerCleanedStringFilterValues(filter.AdvisoryIDs),
		cursorIsSuppression,
	}
}

var supplyChainImpactRetiredOracleQuery string

type supplyChainImpactRoutingDB struct {
	branchRows map[string][][2]string
	// branchRowsPerEntry maps a branch name to a fact kind: the branch then returns
	// one row per entry of its bound list, with the entry as the fact ID.
	branchRowsPerEntry map[string]string
	// scopes maps a repository list value to its (scope_id, generation_id).
	scopes map[string][2]string
	// facts maps a fact ID to its kind for payload pages; missing drops IDs.
	facts   map[string]string
	missing map[string]bool
	// payloads overrides the raw payload bytes for a fact ID (default {"id":..}).
	payloads map[string][]byte
	// misorderOrdered makes the ordered payload page return its rows reversed.
	misorderOrdered bool
	identity        []string
	calls           []supplyChainImpactRoutedCall
	commits         int
}

func supplyChainImpactRowLines(t *testing.T, result supplyChainImpactOracleResult) []string {
	t.Helper()
	lines := make([]string, 0, len(result.Rows)+1)
	for _, row := range result.Rows {
		lines = append(lines, strings.Join([]string{
			row.FactID, row.FactKind, row.ScopeID, row.GenerationID, row.StableFactKey,
			canonicalSupplyChainImpactPayload(t, row.Payload),
		}, "|"))
	}
	return append(lines, "truncated="+strconv.FormatBool(result.Truncated))
}

func supplyChainImpactStatementBuffers(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	statements []supplyChainImpactRecordedStatement,
	mode string,
) (int64, []supplyChainImpactReplay) {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("dedicated replay session: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "RESET plan_cache_mode")
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+mode); err != nil {
		t.Fatalf("set plan_cache_mode: %v", err)
	}
	var total int64
	plans := make([]supplyChainImpactReplay, 0, len(statements))
	for i, statement := range statements {
		name := "scie_replay_" + strconv.Itoa(i)
		if _, err := conn.ExecContext(ctx, "PREPARE "+name+" AS "+statement.Query); err != nil {
			t.Fatalf("prepare replay %d: %v\n%s", i, err, statement.Query)
		}
		literals := make([]string, 0, len(statement.Args))
		for _, arg := range statement.Args {
			literals = append(literals, supplyChainImpactSQLLiteral(t, arg))
		}
		execute := "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE " + name
		if len(literals) > 0 {
			execute += "(" + strings.Join(literals, ", ") + ")"
		}
		var raw []byte
		for run := 0; run < 2; run++ {
			if err := conn.QueryRowContext(ctx, execute).Scan(&raw); err != nil {
				t.Fatalf("explain replay %d: %v", i, err)
			}
		}
		var decoded []struct {
			Plan struct {
				SharedHitBlocks  int64 `json:"Shared Hit Blocks"`
				SharedReadBlocks int64 `json:"Shared Read Blocks"`
			} `json:"Plan"`
		}
		if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded) != 1 {
			t.Fatalf("decode replay plan %d: count=%d err=%v", i, len(decoded), err)
		}
		buffers := decoded[0].Plan.SharedHitBlocks + decoded[0].Plan.SharedReadBlocks
		total += buffers
		plans = append(plans, supplyChainImpactReplay{Buffers: buffers, Plan: string(raw), Query: statement.Query})
		if _, err := conn.ExecContext(ctx, "DEALLOCATE "+name); err != nil {
			t.Fatalf("deallocate replay %d: %v", i, err)
		}
	}
	return total, plans
}

func walkSupplyChainImpactRetiredOracle(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	filter supplychaincore.SupplyChainImpactFactFilter,
) (supplyChainImpactOracleResult, []supplyChainImpactRecordedStatement) {
	t.Helper()
	active.NormalizeSupplyChainImpactFactFilter(&filter)
	var result supplyChainImpactOracleResult
	var statements []supplyChainImpactRecordedStatement
	if active.SupplyChainImpactFactFilterEmpty(filter) {
		return result, nil
	}
	var core, suppressions []supplyChainImpactOracleRow
	cursor, cursorIsSuppression := "", false
	for done := false; !done; {
		args := supplyChainImpactRetiredOracleArgs(filter, cursor, cursorIsSuppression)
		statements = append(statements, supplyChainImpactRecordedStatement{Query: supplyChainImpactRetiredOracleQuery, Args: args})
		page := supplyChainImpactOracleQueryRows(t, ctx, database, supplyChainImpactRetiredOracleQuery, args)
		for _, row := range page {
			isSuppression := row.FactKind == "vulnerability.suppression"
			cursor, cursorIsSuppression = row.FactID, isSuppression
			if !isSuppression {
				core = append(core, row)
				continue
			}
			if len(suppressions) == active.DefaultMaxSupplyChainImpactActiveEvidenceRowsPerCall {
				result.Truncated = true
				done = true
				break
			}
			suppressions = append(suppressions, row)
		}
		if len(page) < listFactsByKindPageSize {
			done = true
		}
	}
	var identity []supplyChainImpactOracleRow
	identityCursor := ""
	for {
		args := []any{filter.SubjectDigests, filter.ImageRefs, filter.RepositoryIDs, filter.RepositoryIDs, filter.RepositoryIDs, identityCursor, listFactsByKindPageSize}
		statements = append(statements, supplyChainImpactRecordedStatement{Query: active.ListCurrentContainerImageIdentitySupportFactsQuery, Args: args})
		page := supplyChainImpactOracleQueryRows(t, ctx, database, active.ListCurrentContainerImageIdentitySupportFactsQuery, args)
		identity = append(identity, page...)
		if len(page) < listFactsByKindPageSize {
			break
		}
		identityCursor = page[len(page)-1].FactID
	}
	result.Rows = append(append(append(result.Rows, core...), identity...), suppressions...)
	return result, statements
}

func widenAnchoredLegBaseScopes(legs []codeCallSymbolDefinitionLeg, unionScopes []string) {
	for i := range legs {
		if len(legs[i].producerScopeIDs) == 0 {
			continue
		}
		legs[i].producerScopeIDs = unionScopeIDs(legs[i].producerScopeIDs, unionScopes)
		if legs[i].baseScopes != nil {
			*legs[i].baseScopes = len(legs[i].producerScopeIDs)
		}
	}
}

func BootstrapDefinitions() []Definition {
	return migrations.BootstrapDefinitions()
}

type Definition = migrations.Definition

// BootstrapOptions controls deferred content indexes, migration progress
// logs, and how the migrator waits on other sessions (#6956) and on
// conflicting table locks (#6738 fix 4).
type BootstrapOptions struct {
	DeferContentSearchIndexes bool
	Logger                    *slog.Logger
	// OwnershipWait bounds how long this bootstrapper waits for another
	// bootstrapper that owns the schema advisory lock before failing. Zero
	// means defaultSchemaOwnershipWait.
	OwnershipWait time.Duration
	// LockRetryBudget bounds the total backoff one migration statement may
	// spend retrying after lock_timeout (SQLSTATE 55P03) before the
	// migrator fails. Zero means defaultSchemaLockRetryBudget.
	LockRetryBudget time.Duration
	// LockTimeout bounds each migration statement's lock acquisition
	// (Postgres lock_timeout). Zero means defaultSchemaLockTimeout. A
	// longer value lets DDL queue for a lock gap instead of failing fast
	// at 5 s; every failed attempt still consumes the shared retry
	// budget, and a bare CREATE/DROP INDEX CONCURRENTLY statement still
	// runs with lock_timeout disabled (#7004).
	LockTimeout time.Duration
}

func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

type baselineTestExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func canonicalSupplyChainImpactPayload(t *testing.T, raw string) string {
	t.Helper()
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("decode payload %q: %v", raw, err)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	return string(encoded)
}

const factRecordSchemaSQL = "" + factRecordBaseSchemaSQL + documentationFactRecordReadIndexesSQL + factRecordReadIndexesSQL + terraformBackendsFactRecordReadIndexesSQL + terraformBackendsOuterLegFactRecordReadIndexesSQL + crossplaneXRDFactRecordReadIndexesSQL + vulnerabilityFactRecordReadIndexesSQL + incidentFactRecordReadIndexesSQL + incidentRuntimeFactRecordReadIndexesSQL + incidentWorkItemFactRecordReadIndexesSQL + codeFlowFactRecordReadIndexesSQL + containerImageIdentityCutoverSchemaSQL + supplyChainImpactFactRecordReadIndexesSQL + secretsIAMTrustChainFactRecordReadIndexesSQL + terraformRemoteStateReadersFactRecordReadIndexesSQL

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

func supplyChainImpactOracleQueryRows(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	query string,
	args []any,
) []supplyChainImpactOracleRow {
	t.Helper()
	rows, err := database.QueryContext(ctx,
		"SELECT fact_id, scope_id, generation_id, fact_kind, stable_fact_key, payload::text FROM ("+query+") AS oracle", args...)
	if err != nil {
		t.Fatalf("run retired oracle statement: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []supplyChainImpactOracleRow
	for rows.Next() {
		var row supplyChainImpactOracleRow
		if err := rows.Scan(&row.FactID, &row.ScopeID, &row.GenerationID, &row.FactKind, &row.StableFactKey, &row.Payload); err != nil {
			t.Fatalf("scan retired oracle row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate retired oracle rows: %v", err)
	}
	return out
}

type supplyChainImpactOracleResult struct {
	Rows      []supplyChainImpactOracleRow
	Truncated bool
}

type supplyChainImpactOracleRow struct {
	FactID, ScopeID, GenerationID, FactKind, StableFactKey string
	Payload                                                string
}

type supplyChainImpactReplay struct {
	Buffers int64
	Plan    string
	Query   string
}

type supplyChainImpactRoutedCall struct {
	// Label is the catalog branch name, or scope_resolution, payload_page,
	// identity.
	Label string
	Args  []any
}

func supplyChainImpactSQLLiteral(t *testing.T, arg any) string {
	t.Helper()
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	switch value := arg.(type) {
	case nil:
		return "NULL"
	case []string:
		if value == nil {
			return "NULL::text[]"
		}
		quoted := make([]string, 0, len(value))
		for _, item := range value {
			quoted = append(quoted, quote(item))
		}
		return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]"
	case string:
		return quote(value)
	case int:
		return strconv.Itoa(value)
	case int64:
		return strconv.FormatInt(value, 10)
	case bool:
		return strconv.FormatBool(value)
	default:
		t.Fatalf("unsupported replay argument type %T", arg)
		return ""
	}
}

func unionBaseRowIsNpmVendored(env facts.Envelope, queriedComposer map[string]struct{}) bool {
	path, _ := env.Payload["relative_path"].(string)
	if !isNodeModulesPath(path) {
		return false
	}
	seenPackageID := false
	for _, item := range codeCallSymbolDefinitionItems(env) {
		if id, _ := item["package_id"].(string); id != "" {
			seenPackageID = true
			if _, ok := queriedComposer[id]; ok {
				return false
			}
		}
	}
	return seenPackageID
}

func unionScopeIDs(a, b []string) []string {
	union := make([]string, 0, len(a)+len(b))
	union = append(union, a...)
	union = append(union, b...)
	slices.Sort(union)
	return slices.Compact(union)
}

func codeCallSymbolDefinitionItems(env facts.Envelope) []map[string]any {
	parsed, _ := env.Payload["parsed_file_data"].(map[string]any)
	if parsed == nil {
		return nil
	}
	var items []map[string]any
	for _, array := range []string{"functions", "classes", "structs", "interfaces", "type_aliases"} {
		definitions, _ := parsed[array].([]any)
		for _, definition := range definitions {
			if item, ok := definition.(map[string]any); ok {
				items = append(items, item)
			}
		}
	}
	return items
}

const codeFlowFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_code_flow_repo_idx ON fact_records ((payload->>'repo_id'), scope_id, generation_id, fact_id) WHERE fact_kind IN ('code_taint_evidence', 'code_interproc_evidence', 'code_dataflow_function');
`

const containerImageIdentityCutoverSchemaSQL = `
DO $migration$
BEGIN
    EXECUTE $ddl$
        CREATE TABLE IF NOT EXISTS container_image_identity_cutovers (
            scope_id TEXT NOT NULL
                REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
            generation_id TEXT NOT NULL
                REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
            activated_by_work_item_id TEXT NOT NULL,
            activated_by_claim_epoch BIGINT NOT NULL
                CONSTRAINT container_image_identity_cutovers_claim_epoch_check
                CHECK (activated_by_claim_epoch > 0),
            cutover_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
            PRIMARY KEY (scope_id, generation_id)
        )
    $ddl$;

    ALTER TABLE fact_work_items
        ADD COLUMN IF NOT EXISTS container_image_identity_v2_required
            BOOLEAN NOT NULL DEFAULT FALSE,
        ADD COLUMN IF NOT EXISTS container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
        ADD COLUMN IF NOT EXISTS container_image_identity_v2_authorized_status
            TEXT NOT NULL DEFAULT '';

    DROP TRIGGER IF EXISTS fact_work_items_container_image_identity_claim_epoch_advance
        ON fact_work_items;

    UPDATE fact_work_items
    SET container_image_identity_claim_epoch = GREATEST(attempt_count::BIGINT, 1)
    WHERE stage = 'reducer'
      AND domain = 'container_image_identity'
      AND container_image_identity_claim_epoch = 0
      AND status IN ('claimed', 'running', 'succeeded');

    ALTER TABLE container_image_identity_cutovers
        ADD COLUMN IF NOT EXISTS activated_by_work_item_id TEXT,
        ADD COLUMN IF NOT EXISTS activated_by_claim_epoch BIGINT;

    IF EXISTS (
        SELECT 1
        FROM container_image_identity_cutovers AS cutover
        LEFT JOIN fact_work_items AS work_item
          ON work_item.scope_id = cutover.scope_id
         AND work_item.generation_id = cutover.generation_id
         AND work_item.stage = 'reducer'
         AND work_item.domain = 'container_image_identity'
        GROUP BY cutover.scope_id, cutover.generation_id
        HAVING COUNT(work_item.work_item_id) <> 1
    ) THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'container image identity cutover requires exactly one reducer work item';
    END IF;

    UPDATE container_image_identity_cutovers AS cutover
    SET activated_by_work_item_id = work_item.work_item_id,
        activated_by_claim_epoch =
            work_item.container_image_identity_claim_epoch
    FROM fact_work_items AS work_item
    WHERE work_item.scope_id = cutover.scope_id
      AND work_item.generation_id = cutover.generation_id
      AND work_item.stage = 'reducer'
      AND work_item.domain = 'container_image_identity'
      AND (
          cutover.activated_by_work_item_id IS NULL
          OR cutover.activated_by_claim_epoch IS NULL
      );

    IF EXISTS (
        SELECT 1
        FROM container_image_identity_cutovers
        WHERE activated_by_work_item_id IS NULL
           OR activated_by_claim_epoch IS NULL
           OR activated_by_claim_epoch <= 0
    ) THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'container image identity cutover has invalid activation provenance';
    END IF;

    ALTER TABLE container_image_identity_cutovers
        ALTER COLUMN activated_by_work_item_id SET NOT NULL,
        ALTER COLUMN activated_by_claim_epoch SET NOT NULL;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'container_image_identity_cutovers'::regclass
          AND conname = 'container_image_identity_cutovers_claim_epoch_check'
    ) THEN
        ALTER TABLE container_image_identity_cutovers
            ADD CONSTRAINT container_image_identity_cutovers_claim_epoch_check
            CHECK (activated_by_claim_epoch > 0);
    END IF;

    IF EXISTS (
        SELECT 1
        FROM fact_work_items AS work_item
        WHERE work_item.stage = 'reducer'
          AND work_item.domain = 'container_image_identity'
          AND work_item.container_image_identity_v2_required
          AND (
                work_item.container_image_identity_v2_authorized_status = ''
                OR work_item.status <> work_item.container_image_identity_v2_authorized_status
                OR work_item.status NOT IN (
                    'pending',
                    'claimed',
                    'running',
                    'retrying',
                    'succeeded',
                    'failed',
                    'dead_letter',
                    'superseded'
                )
          )
    ) THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'container image identity cutover has invalid queue fence state';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM container_image_identity_cutovers AS cutover
        JOIN fact_work_items AS work_item
          ON work_item.scope_id = cutover.scope_id
         AND work_item.generation_id = cutover.generation_id
         AND work_item.stage = 'reducer'
         AND work_item.domain = 'container_image_identity'
        WHERE NOT work_item.container_image_identity_v2_required
          AND work_item.status NOT IN ('claimed', 'running', 'succeeded')
    ) THEN
        RAISE EXCEPTION USING
            ERRCODE = '55000',
            MESSAGE = 'container image identity cutover has invalid queue fence state';
    END IF;

    UPDATE fact_work_items AS work_item
    SET status = CASE
            WHEN work_item.status IN ('claimed', 'running') THEN 'running'
            ELSE work_item.status
        END,
        container_image_identity_v2_required = TRUE,
        container_image_identity_v2_authorized_status = CASE
            WHEN work_item.status IN ('claimed', 'running') THEN 'running'
            ELSE work_item.status
        END
    FROM container_image_identity_cutovers AS cutover
    WHERE work_item.scope_id = cutover.scope_id
      AND work_item.generation_id = cutover.generation_id
      AND work_item.stage = 'reducer'
      AND work_item.domain = 'container_image_identity'
      AND NOT work_item.container_image_identity_v2_required;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conrelid = 'fact_work_items'::regclass
          AND conname = 'fact_work_items_container_image_identity_v2_status_check'
    ) THEN
        ALTER TABLE fact_work_items
            ADD CONSTRAINT fact_work_items_container_image_identity_v2_status_check
            CHECK (
                NOT container_image_identity_v2_required
                OR status = container_image_identity_v2_authorized_status
            );
    END IF;

` + containerImageIdentityClaimEpochTriggerSchemaSQL + `

    EXECUTE $ddl$
        CREATE OR REPLACE FUNCTION guard_container_image_identity_cutover_marker()
        RETURNS trigger
        LANGUAGE plpgsql
        AS $function$
        DECLARE
            cache_key TEXT;
            marker_key_state TEXT;
            marker_exists BOOLEAN;
            work_item_count INTEGER;
            work_item_required BOOLEAN;
            work_item_status TEXT;
            work_item_authorized_status TEXT;
        BEGIN
            IF current_setting('transaction_isolation') NOT IN (
                'read committed',
                'read uncommitted'
            ) THEN
                RAISE EXCEPTION
                    'legacy container image identity writes require read committed isolation during image_ref_v2 cutover';
            END IF;
            cache_key :=
                length(NEW.scope_id)::TEXT || ':' || NEW.scope_id ||
                length(NEW.generation_id)::TEXT || ':' || NEW.generation_id;
            marker_key_state := current_setting(
                'eshu_internal.container_image_identity_marker_key_v1', TRUE
            );
            IF COALESCE(marker_key_state, '') <> ''
                AND marker_key_state <> cache_key THEN
                RAISE EXCEPTION USING
                    ERRCODE = '55000',
                    MESSAGE = 'container image identity cutover supports one scope generation per transaction';
            END IF;
            SELECT
                status,
                container_image_identity_v2_required,
                container_image_identity_v2_authorized_status
            INTO work_item_status, work_item_required, work_item_authorized_status
            FROM fact_work_items
            WHERE work_item_id = NEW.activated_by_work_item_id
              AND scope_id = NEW.scope_id
              AND generation_id = NEW.generation_id
              AND stage = 'reducer'
              AND domain = 'container_image_identity'
              AND container_image_identity_claim_epoch =
                  NEW.activated_by_claim_epoch
            FOR UPDATE;
            GET DIAGNOSTICS work_item_count = ROW_COUNT;
            IF work_item_count <> 1 THEN
                RAISE EXCEPTION USING
                    ERRCODE = '55000',
                    MESSAGE = 'container image identity cutover requires the exact current claim epoch';
            END IF;
            SELECT EXISTS (
                SELECT 1
                FROM container_image_identity_cutovers
                WHERE scope_id = NEW.scope_id
                  AND generation_id = NEW.generation_id
            )
            INTO marker_exists;
            IF marker_exists THEN
                IF NOT work_item_required
                    OR NOT (
                        (
                            work_item_status = 'claimed'
                            AND work_item_authorized_status = 'claimed'
                        )
                        OR (
                            work_item_status = 'running'
                            AND work_item_authorized_status = 'running'
                        )
                        OR (
                            work_item_status = 'succeeded'
                            AND work_item_authorized_status = 'succeeded'
                        )
                    ) THEN
                    RAISE EXCEPTION USING
                        ERRCODE = '55000',
                        MESSAGE = 'existing container image identity cutover has invalid queue fence state';
                END IF;
                IF work_item_status = 'claimed' THEN
                    UPDATE fact_work_items AS work_item
                    SET status = 'running',
                        container_image_identity_v2_authorized_status = 'running'
                    WHERE work_item.work_item_id = NEW.activated_by_work_item_id
                      AND work_item.scope_id = NEW.scope_id
                      AND work_item.generation_id = NEW.generation_id
                      AND work_item.stage = 'reducer'
                      AND work_item.domain = 'container_image_identity'
                      AND work_item.container_image_identity_claim_epoch =
                          NEW.activated_by_claim_epoch
                      AND work_item.container_image_identity_v2_required
                      AND work_item.status = 'claimed'
                      AND work_item.container_image_identity_v2_authorized_status = 'claimed';
                    GET DIAGNOSTICS work_item_count = ROW_COUNT;
                    IF work_item_count <> 1 THEN
                        RAISE EXCEPTION USING
                            ERRCODE = '55000',
                            MESSAGE = 'existing container image identity cutover requires the exact active claim epoch';
                    END IF;
                END IF;
            ELSE
                UPDATE fact_work_items AS work_item
                SET status = 'running',
                    container_image_identity_v2_required = TRUE,
                    container_image_identity_v2_authorized_status = 'running'
                WHERE work_item.work_item_id = NEW.activated_by_work_item_id
                  AND work_item.scope_id = NEW.scope_id
                  AND work_item.generation_id = NEW.generation_id
                  AND work_item.stage = 'reducer'
                  AND work_item.domain = 'container_image_identity'
                  AND work_item.container_image_identity_claim_epoch = NEW.activated_by_claim_epoch
                  AND work_item.status IN ('claimed', 'running')
                  AND (
                        (
                            NOT work_item.container_image_identity_v2_required
                            AND work_item.container_image_identity_v2_authorized_status = ''
                        )
                        OR (
                            work_item.container_image_identity_v2_required
                            AND work_item.container_image_identity_v2_authorized_status =
                                work_item.status
                        )
                  );
                GET DIAGNOSTICS work_item_count = ROW_COUNT;
                IF work_item_count <> 1 THEN
                    RAISE EXCEPTION USING
                        ERRCODE = '55000',
                        MESSAGE = 'container image identity first cutover requires the exact active claim epoch';
                END IF;
            END IF;
            PERFORM pg_advisory_xact_lock(
                hashtextextended(
                    NEW.scope_id || E'\x1f' || NEW.generation_id,
                    5854
                )
            );
            PERFORM set_config(
                'eshu_internal.container_image_identity_marker_key_v1',
                cache_key,
                TRUE
            );
            RETURN NEW;
        END;
        $function$
    $ddl$;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'container_image_identity_cutovers'::regclass
          AND tgname = 'container_image_identity_cutover_marker_guard'
          AND NOT tgisinternal
    ) THEN
        EXECUTE $ddl$
            CREATE TRIGGER container_image_identity_cutover_marker_guard
            BEFORE INSERT ON container_image_identity_cutovers
            FOR EACH ROW
            EXECUTE FUNCTION guard_container_image_identity_cutover_marker()
        $ddl$;
    END IF;

    EXECUTE $ddl$
        CREATE OR REPLACE FUNCTION guard_legacy_container_image_identity_statement()
        RETURNS trigger
        LANGUAGE plpgsql
        AS $function$
        DECLARE
            legacy_scope_id TEXT;
            legacy_generation_id TEXT;
            legacy_key_count INTEGER;
            cutover_exists BOOLEAN;
        BEGIN
            EXECUTE format(
                'SELECT
                    min(scope_id),
                    min(generation_id),
                    count(*)
                 FROM (
                    SELECT DISTINCT scope_id, generation_id
                    FROM %I
                    WHERE fact_kind = ''reducer_container_image_identity''
                      AND COALESCE(
                          payload->>''identity_format'',
                          ''''
                      ) <> ''image_ref_v2''
                    LIMIT 2
                ) AS legacy_keys',
                TG_ARGV[0]
            )
            INTO
                legacy_scope_id,
                legacy_generation_id,
                legacy_key_count;
            IF legacy_key_count > 1 THEN
                RAISE EXCEPTION USING
                    ERRCODE = '55000',
                    MESSAGE = 'legacy container image identity writer statement spans multiple scope generations';
            END IF;
            IF legacy_key_count = 1 THEN
                IF current_setting('transaction_isolation') NOT IN (
                    'read committed',
                    'read uncommitted'
                ) THEN
                    RAISE EXCEPTION
                        'legacy container image identity writes require read committed isolation during image_ref_v2 cutover';
                END IF;
                PERFORM pg_advisory_xact_lock(
                    hashtextextended(
                        legacy_scope_id || E'\x1f' ||
                            legacy_generation_id,
                        5854
                    )
                );
                EXECUTE format(
                    'SELECT EXISTS (
                        SELECT 1
                        FROM %I.container_image_identity_cutovers AS cutover
                        WHERE cutover.scope_id = $1
                          AND cutover.generation_id = $2
                    )',
                    TG_TABLE_SCHEMA
                )
                INTO cutover_exists
                USING legacy_scope_id, legacy_generation_id;
                IF cutover_exists THEN
                    RAISE EXCEPTION USING
                        ERRCODE = '55000',
                        MESSAGE = 'legacy container image identity writer is incompatible with completed image_ref_v2 cutover';
                END IF;
            END IF;
            RETURN NULL;
        END;
        $function$
    $ddl$;

    DROP TRIGGER IF EXISTS
        fact_records_legacy_container_image_identity_cutover_guard
        ON fact_records;
    DROP FUNCTION IF EXISTS guard_legacy_container_image_identity_fact() CASCADE;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'fact_records'::regclass
          AND tgname =
              'fact_records_legacy_container_image_identity_cutover_guard_update_statement'
          AND NOT tgisinternal
    ) THEN
        EXECUTE $ddl$
            CREATE TRIGGER fact_records_legacy_container_image_identity_cutover_guard_update_statement
            AFTER UPDATE ON fact_records
            REFERENCING NEW TABLE AS updated_rows
            FOR EACH STATEMENT
            EXECUTE FUNCTION guard_legacy_container_image_identity_statement('updated_rows')
        $ddl$;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_trigger
        WHERE tgrelid = 'fact_records'::regclass
          AND tgname =
              'fact_records_legacy_container_image_identity_cutover_guard_insert_statement'
          AND NOT tgisinternal
    ) THEN
        EXECUTE $ddl$
            CREATE TRIGGER fact_records_legacy_container_image_identity_cutover_guard_insert_statement
            AFTER INSERT ON fact_records
            REFERENCING NEW TABLE AS inserted_rows
            FOR EACH STATEMENT
            EXECUTE FUNCTION guard_legacy_container_image_identity_statement('inserted_rows')
        $ddl$;
    END IF;

    DROP TRIGGER IF EXISTS
        fact_work_items_container_image_identity_ack_guard
        ON fact_work_items;
    DROP FUNCTION IF EXISTS guard_container_image_identity_ack();
END;
$migration$;

CREATE INDEX IF NOT EXISTS
    fact_records_container_image_identity_legacy_cleanup_idx
ON fact_records (scope_id, generation_id, fact_id)
WHERE fact_kind = 'reducer_container_image_identity'
  AND is_tombstone = FALSE
  AND COALESCE(payload->>'identity_format', '') <> 'image_ref_v2';
`

const crossplaneXRDFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_crossplane_xrd_entity_idx
    ON fact_records (scope_id, generation_id, observed_at, fact_id)
    WHERE fact_kind = 'content_entity'
      AND source_system = 'git'
      AND is_tombstone = FALSE
      AND (
          payload->>'entity_type' = 'CrossplaneXRD'
          OR payload->>'entity_kind' = 'CrossplaneXRD'
      );
`

const documentationFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_documentation_sources_observed_idx ON fact_records (observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_source' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_read_idx ON fact_records (observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_filter_idx ON fact_records ((payload->>'finding_type'), (payload->>'source_id'), (payload->>'document_id'), (payload->>'status'), (payload->>'truth_level'), (payload->>'freshness_state'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_findings_visible_idx ON fact_records ((payload->>'finding_type'), (payload->>'source_id'), (payload->>'document_id'), (payload->>'status'), (payload->>'truth_level'), (payload->>'freshness_state'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_finding' AND is_tombstone = FALSE AND (payload->'permissions'->>'viewer_can_read_source') = 'true' AND LOWER(COALESCE(payload->'permissions'->>'source_acl_evaluated', 'true')) <> 'false' AND LOWER(COALESCE(payload->'states'->>'permission_decision', '')) <> 'denied';

CREATE INDEX IF NOT EXISTS fact_records_documentation_packets_finding_idx ON fact_records (COALESCE(payload->>'finding_id', payload->'finding'->>'finding_id'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_evidence_packet' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_packets_packet_idx ON fact_records ((payload->>'packet_id'), observed_at DESC, fact_id DESC) WHERE fact_kind = 'documentation_evidence_packet' AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_documentation_target_refs_idx ON fact_records USING GIN (payload jsonb_path_ops) WHERE fact_kind IN ('documentation_entity_mention', 'documentation_claim_candidate', 'documentation_finding') AND is_tombstone = FALSE;
`

const factRecordBaseSchemaSQL = `
CREATE TABLE IF NOT EXISTS fact_records (
    fact_id TEXT PRIMARY KEY,
    scope_id TEXT NOT NULL REFERENCES ingestion_scopes(scope_id) ON DELETE CASCADE,
    generation_id TEXT NOT NULL REFERENCES scope_generations(generation_id) ON DELETE CASCADE,
    fact_kind TEXT NOT NULL,
    stable_fact_key TEXT NOT NULL,
    schema_version TEXT NOT NULL DEFAULT '0.0.0',
    collector_kind TEXT NOT NULL DEFAULT 'unknown',
    fencing_token BIGINT NOT NULL DEFAULT 0,
    source_confidence TEXT NOT NULL DEFAULT 'unknown',
    source_system TEXT NOT NULL,
    source_fact_key TEXT NOT NULL,
    source_uri TEXT NULL,
    source_record_id TEXT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    ingested_at TIMESTAMPTZ NOT NULL,
    is_tombstone BOOLEAN NOT NULL DEFAULT FALSE,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb
);

ALTER TABLE fact_records
    ADD COLUMN IF NOT EXISTS schema_version TEXT NOT NULL DEFAULT '0.0.0';

ALTER TABLE fact_records
    ADD COLUMN IF NOT EXISTS collector_kind TEXT NOT NULL DEFAULT 'unknown';

ALTER TABLE fact_records
    ADD COLUMN IF NOT EXISTS fencing_token BIGINT NOT NULL DEFAULT 0;

ALTER TABLE fact_records
    ADD COLUMN IF NOT EXISTS source_confidence TEXT NOT NULL DEFAULT 'unknown';
CREATE INDEX IF NOT EXISTS fact_records_scope_generation_idx
    ON fact_records (scope_id, generation_id, fact_kind, observed_at DESC);
CREATE INDEX IF NOT EXISTS fact_records_collector_status_active_idx
    ON fact_records (
        scope_id,
        generation_id,
        source_system,
        fact_kind,
        observed_at DESC,
        ingested_at DESC
    )
    WHERE is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_active_repository_idx
    ON fact_records (observed_at ASC, fact_id ASC, generation_id)
    WHERE fact_kind = 'repository'
      AND source_system = 'git';

CREATE INDEX IF NOT EXISTS fact_records_active_oci_warning_idx
    ON fact_records (
        observed_at ASC,
        fact_id ASC,
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'oci_registry.warning'
      AND source_system = 'oci_registry'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_terraform_state_warning_idx
    ON fact_records (scope_id, observed_at DESC, fact_id DESC)
    WHERE fact_kind = 'terraform_state_warning';

CREATE INDEX IF NOT EXISTS fact_records_framework_routes_repo_path_idx
    ON fact_records ((payload->>'repo_id'), (payload->>'relative_path'))
    WHERE fact_kind = 'file'
      AND payload->'parsed_file_data'->'framework_semantics' IS NOT NULL
      AND jsonb_array_length(
          COALESCE(payload->'parsed_file_data'->'framework_semantics'->'frameworks', '[]'::jsonb)
      ) > 0;

CREATE INDEX IF NOT EXISTS fact_records_jvm_reachability_repo_file_idx
    ON fact_records ((payload->>'repo_id'), observed_at ASC, fact_id ASC, generation_id)
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND is_tombstone = FALSE
      AND (
          LOWER(COALESCE(payload->'parsed_file_data'->>'lang', '')) IN ('java', 'kotlin', 'scala')
          OR payload->>'relative_path' LIKE '%.java'
          OR payload->>'relative_path' LIKE '%.kt'
          OR payload->>'relative_path' LIKE '%.kts'
          OR payload->>'relative_path' LIKE '%.scala'
          OR payload->>'relative_path' LIKE '%.sc'
      );
`

const factRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_active_package_dependency_folded_entity_idx
    ON fact_records (
        (payload->'entity_metadata'->>'package_manager'),
        ((LOWER(TRIM(fact_records.payload->>'entity_name') COLLATE "C")) COLLATE "default"),
        observed_at ASC,
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'content_entity'
      AND source_system = 'git'
      AND payload->>'entity_type' = 'Variable'
      AND payload->'entity_metadata'->>'config_kind' = 'dependency';

CREATE INDEX IF NOT EXISTS fact_records_package_correlations_v2_lookup_idx
    ON fact_records (
        (payload->>'package_id'),
        (payload->>'repository_id'),
        (payload->>'relationship_kind'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind IN (
        'reducer_package_ownership_correlation',
        'reducer_package_consumption_correlation',
        'reducer_package_publication_correlation'
    )
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_package_correlations_v2_repository_lookup_idx
    ON fact_records (
        (payload->>'repository_id'),
        (payload->>'package_id'),
        (payload->>'relationship_kind'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind IN (
        'reducer_package_ownership_correlation',
        'reducer_package_consumption_correlation',
        'reducer_package_publication_correlation'
    )
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_lookup_idx
    ON fact_records (
        (payload->>'repository_id'),
        (payload->>'commit_sha'),
        (payload->>'artifact_digest'),
        (payload->>'environment'),
        (payload->>'outcome'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_run_lookup_idx
    ON fact_records (
        (payload->>'run_id'),
        (payload->>'provider'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_commit_lookup_idx
    ON fact_records (
        (payload->>'commit_sha'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_artifact_lookup_idx
    ON fact_records (
        (payload->>'artifact_digest'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_image_ref_idx
    ON fact_records (
        (payload->>'image_ref'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_run_correlations_environment_lookup_idx
    ON fact_records (
        (payload->>'environment'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_ci_cd_run_correlation'
      AND is_tombstone = FALSE;

-- #5747: workload filters resolve current repository context from active
-- workload-identity facts. These dimension-first indexes prevent a filter from
-- probing every active scope before it can identify the matching repository.
CREATE INDEX IF NOT EXISTS fact_records_workload_identity_workload_idx
    ON fact_records ((payload->>'workload_id'), fact_id ASC, generation_id)
    WHERE fact_kind = 'reducer_workload_identity'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_workload_identity_entity_keys_idx
    ON fact_records USING GIN ((payload->'entity_keys'))
    WHERE fact_kind = 'reducer_workload_identity'
      AND is_tombstone = FALSE;

-- #8835: normalized fallback indexes match the five immutable concurrent
-- migrations. Exact-value reads still use the existing raw indexes.
CREATE INDEX IF NOT EXISTS fact_records_workload_identity_workload_trim_idx
    ON fact_records (BTRIM(payload->>'workload_id'))
    WHERE fact_kind = 'reducer_workload_identity' AND is_tombstone = FALSE AND jsonb_typeof(payload->'workload_id') = 'string' AND payload->>'workload_id' IS DISTINCT FROM BTRIM(payload->>'workload_id');

CREATE INDEX IF NOT EXISTS fact_records_workload_identity_entity_trim_idx
    ON fact_records (fact_id)
    WHERE fact_kind = 'reducer_workload_identity' AND is_tombstone = FALSE AND jsonb_path_exists(payload->'entity_keys', 'lax $[*] ? (@.type() == "string" && @ like_regex "(^ | $)")');

CREATE INDEX IF NOT EXISTS fact_records_service_catalog_workload_trim_idx
    ON fact_records (BTRIM(payload->>'workload_id'))
    WHERE fact_kind = 'reducer_service_catalog_correlation' AND is_tombstone = FALSE AND jsonb_typeof(payload->'workload_id') = 'string' AND payload->>'workload_id' IS DISTINCT FROM BTRIM(payload->>'workload_id');

CREATE INDEX IF NOT EXISTS fact_records_service_catalog_service_trim_idx
    ON fact_records (BTRIM(payload->>'service_id'))
    WHERE fact_kind = 'reducer_service_catalog_correlation' AND is_tombstone = FALSE AND jsonb_typeof(payload->'service_id') = 'string' AND payload->>'service_id' IS DISTINCT FROM BTRIM(payload->>'service_id');

CREATE INDEX IF NOT EXISTS fact_records_ci_cd_environment_trim_idx
    ON fact_records (BTRIM(payload->>'environment'))
    WHERE fact_kind = 'reducer_ci_cd_run_correlation' AND is_tombstone = FALSE AND jsonb_typeof(payload->'environment') = 'string' AND payload->>'environment' IS DISTINCT FROM BTRIM(payload->>'environment');

CREATE INDEX IF NOT EXISTS fact_records_security_alert_repository_lookup_idx
    ON fact_records (
        (payload->>'repository_id'),
        (payload->>'provider'),
        (payload->>'package_id'),
        (payload->>'provider_state'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'security_alert.repository_alert'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_cve_ids_idx
    ON fact_records USING GIN ((payload->'cve_ids'))
    WHERE fact_kind = 'security_alert.repository_alert'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_ghsa_ids_idx
    ON fact_records USING GIN ((payload->'ghsa_ids'))
    WHERE fact_kind = 'security_alert.repository_alert'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_lookup_idx
    ON fact_records (
        (payload->>'repository_id'),
        (payload->>'package_id'),
        (payload->>'reconciliation_status'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_provider_repository_
    ON fact_records (
        (payload->>'provider_repository_id'),
        (payload->>'package_id'),
        (payload->>'reconciliation_status'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_scope_idx
    ON fact_records (
        (payload->>'scope_id'),
        (payload->>'package_id'),
        (payload->>'reconciliation_status'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_provider_idx
    ON fact_records (
        (payload->>'provider'),
        (payload->>'provider_state'),
        (payload->>'reconciliation_status'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_cve_ids_idx
    ON fact_records USING GIN ((payload->'cve_ids'))
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_security_alert_reconciliation_ghsa_ids_idx
    ON fact_records USING GIN ((payload->'ghsa_ids'))
    WHERE fact_kind = 'reducer_security_alert_reconciliation'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_vulnerability_affected_package_lookup_idx
    ON fact_records (
        (payload->>'package_id'),
        (payload->>'cve_id'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'vulnerability.affected_package'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_vulnerability_affected_product_lookup_idx
    ON fact_records (
        (payload->>'cve_id'),
        (payload->>'criteria'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'vulnerability.affected_product'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_sbom_component_purl_idx
    ON fact_records (
        (payload->>'purl'),
        (payload->>'document_id'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'sbom.component'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_sbom_component_cpe_idx
    ON fact_records (
        (payload->>'cpe'),
        (payload->>'document_id'),
        fact_id ASC,
        generation_id
    )
    WHERE fact_kind = 'sbom.component'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_aws_ssm_host_app_name_lookup_idx
    ON fact_records (
        (LOWER(COALESCE(payload->>'name', ''))) text_pattern_ops,
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'aws_ssm_host_application'
      AND is_tombstone = FALSE;

CREATE INDEX IF NOT EXISTS fact_records_aws_ssm_host_instance_lookup_idx
    ON fact_records (
        fact_kind,
        (payload->>'instance_id'),
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind IN ('aws_ssm_host_application', 'aws_ssm_host_platform')
      AND is_tombstone = FALSE;
`

const incidentFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_incident_context_record_lookup_idx ON fact_records (source_system, (payload->>'provider_incident_id'), scope_id, observed_at DESC, fact_id ASC) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_record_source_record_idx ON fact_records (source_system, source_record_id, scope_id, observed_at DESC, fact_id ASC) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE AND source_record_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_timeline_lookup_idx ON fact_records (scope_id, generation_id, (payload->>'provider_incident_id'), (payload->>'created_at'), fact_id ASC) WHERE fact_kind = 'incident.lifecycle_event' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_context_change_services_idx ON fact_records USING GIN (payload jsonb_path_ops) WHERE fact_kind = 'change.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_repository_correlation_service_idx ON fact_records ((payload->>'repository_id'), (payload->>'provider'), (payload->>'provider_service_id'), fact_id ASC, generation_id) WHERE fact_kind = 'reducer_incident_repository_correlation' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_record_provider_service_idx ON fact_records ((COALESCE(payload->'service'->>'id', payload->>'service_id', '')), (payload->>'provider'), fact_id ASC, generation_id) WHERE fact_kind = 'incident.record' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_incident_routing_applied_service_idx ON fact_records ((payload->>'provider_object_id'), stable_fact_key, fact_id ASC, generation_id) WHERE fact_kind = 'incident_routing.applied_pagerduty_resource' AND is_tombstone = FALSE AND payload->>'resource_class' = 'service';
CREATE INDEX IF NOT EXISTS fact_records_incident_routing_observed_service_idx ON fact_records ((COALESCE(NULLIF(payload->>'provider_object_id', ''), payload->>'service_id', '')), stable_fact_key, fact_id ASC, generation_id) WHERE fact_kind = 'incident_routing.observed_pagerduty_service' AND is_tombstone = FALSE;
`

const incidentRuntimeFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_service_catalog_operational_link_url_idx ON fact_records ((payload->>'url'), (payload->>'provider'), (payload->>'entity_ref'), fact_id ASC) WHERE fact_kind = 'service_catalog.operational_link' AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_kubernetes_correlation_image_lookup_idx ON fact_records ((payload->>'source_digest'), (payload->>'image_ref'), (payload->>'outcome'), fact_id ASC) WHERE fact_kind = 'reducer_kubernetes_correlation' AND is_tombstone = FALSE;
`

const incidentWorkItemFactRecordReadIndexesSQL = `CREATE INDEX IF NOT EXISTS fact_records_work_item_record_key_idx ON fact_records ((payload->>'work_item_key'), fact_id ASC) WHERE fact_kind = 'work_item.record' AND is_tombstone = FALSE;
`

func isNodeModulesPath(path string) bool {
	segments := strings.Split(path, "/")
	for _, segment := range segments[:len(segments)-1] {
		if strings.HasPrefix(strings.ToLower(segment), "node_modules") {
			return true
		}
	}
	return false
}

const secretsIAMTrustChainFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_secrets_iam_trust_chain_idx
    ON fact_records (observed_at ASC, fact_id ASC)
    WHERE fact_kind IN (
        'aws_iam_principal',
        'aws_iam_trust_policy',
        'aws_iam_permission_policy',
        'aws_iam_policy_attachment',
        'aws_iam_permission_boundary',
        'gcp_iam_principal',
        'gcp_iam_trust_policy',
        'gcp_iam_permission_policy',
        'k8s_service_account',
        'k8s_workload_identity_use',
        'k8s_gcp_workload_identity_binding',
        'k8s_service_account_token_posture',
        'eks_irsa_annotation',
        'eks_pod_identity_association',
        'vault_auth_role',
        'vault_acl_policy',
        'vault_kv_metadata',
        'secrets_iam_coverage_warning'
    )
      AND is_tombstone = FALSE;
`

const supplyChainImpactFactRecordReadIndexesSQL = `
-- #11376: the ecosystem arm of the package-keyed holder read
-- (FindPackageHolderCandidatesQuery). The folded ecosystem expression leads
-- so the requested spellings ride as an Index Cond instead of a heap
-- filter; scope_id and generation_id ride along for the active-generation
-- join. Migration 347 builds it concurrently on existing deployments; the
-- expressions must stay byte-identical to the query predicate or the
-- planner cannot use it.
CREATE INDEX IF NOT EXISTS fact_records_vuln_pkg_eco_scope_gen_active_idx
    ON fact_records (
        ((LOWER(BTRIM(payload->>'ecosystem') COLLATE "C")) COLLATE "default"),
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'vulnerability.affected_package'
      AND is_tombstone = FALSE;

-- #11743: the CPE 2.3 (part:vendor:product) key index backing NVD-to-SBOM
-- arrival-order convergence (FindSBOMProductHolderCandidatesQuery). Migration
-- 374 builds it concurrently on existing deployments; the expression and
-- predicate must stay byte-identical to SBOMComponentCPEProductKeyExpr or the
-- planner cannot prove the partial index under generic plans.
CREATE INDEX IF NOT EXISTS fact_records_sbom_component_cpe_product_idx
    ON fact_records (
        ((CASE
            WHEN strpos(payload->>'cpe', '\') = 0 THEN
                CASE WHEN lower(left(btrim(payload->>'cpe'), 8) COLLATE "C") = 'cpe:2.3:'
                     THEN lower(split_part(btrim(payload->>'cpe'), ':', 3) || ':' || split_part(btrim(payload->>'cpe'), ':', 4) || ':' || split_part(btrim(payload->>'cpe'), ':', 5) COLLATE "C")
                END
            ELSE substring(lower(btrim(payload->>'cpe') COLLATE "C") FROM '^cpe:2\.3:((?:\\.|[^:\\])+:(?:\\.|[^:\\])+:(?:\\.|[^:\\])+):')
        END) COLLATE "default"),
        scope_id,
        generation_id
    )
    WHERE fact_kind = 'sbom.component'
      AND is_tombstone = FALSE
      AND COALESCE(payload->>'cpe', '') <> '';
` + supplyChainImpactForeignMemberTokensFunctionSQL

const terraformBackendsFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_backends_active_idx
    ON fact_records (scope_id, generation_id, (payload->>'repo_id'))
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END > 0;
`

const terraformBackendsOuterLegFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_backends_outer_leg_idx
    ON fact_records (scope_id, generation_id, (payload->>'repo_id'))
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND (
          CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_backends') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_backends')
            ELSE 0
          END
        + CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_variables') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_variables')
            ELSE 0
          END
        + CASE
            WHEN jsonb_typeof(payload->'parsed_file_data'->'terraform_locals') = 'array'
            THEN jsonb_array_length(payload->'parsed_file_data'->'terraform_locals')
            ELSE 0
          END
      ) > 0;
`

const terraformRemoteStateReadersFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_terraform_remote_state_readers_idx
    ON fact_records (scope_id, generation_id)
    WHERE fact_kind = 'file'
      AND source_system = 'git'
      AND (payload->'parsed_file_data'->'terraform_data_sources') @> '[{"data_type": "terraform_remote_state"}]'
      AND is_tombstone = FALSE;
`

const vulnerabilityFactRecordReadIndexesSQL = `
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_cve_lookup_v2_idx ON fact_records ((payload->>'cve_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_advisory_lookup_v2_idx ON fact_records ((payload->>'advisory_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_ghsa_lookup_v2_idx ON fact_records ((payload->>'ghsa_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_package_purl_lookup_idx ON fact_records ((payload->>'purl'), (payload->>'cve_id'), fact_id ASC, generation_id) WHERE fact_kind = 'vulnerability.affected_package' AND is_tombstone = FALSE;
-- #9474: the package legs of the advisory-evidence read (ListEvidenceQuery)
-- probe package_id/purl across all advisory kinds, not only
-- vulnerability.affected_package (GitLab CVE envelopes carry package_id).
-- Each package OR leg is split into an affected_package slice and a
-- five-kind slice; these two partial indexes give the five-kind slices the
-- same v2 leader shape as the cve/advisory/ghsa lookups above so the
-- planner proves the partial predicate per leg instead of keyset-scanning.
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_package_lookup_v2_idx ON fact_records ((payload->>'package_id'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_active_purl_lookup_v2_idx ON fact_records ((payload->>'purl'), scope_id, generation_id, fact_kind, fact_id ASC) WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_product', 'vulnerability.epss_score', 'vulnerability.known_exploited', 'vulnerability.reference') AND is_tombstone = FALSE;
-- #3389: the advisory catalog (GET /api/v0/supply-chain/advisories) enumerates
-- every active vulnerability.cve fact (the catalog spine), every active
-- vulnerability.affected_package fact (the affected/affected_rollup CTE), and
-- every active vulnerability.known_exploited fact (the KEV CTE) with no cve_id
-- anchor. The payload-leading vulnerability indexes above cannot bound that
-- no-anchor enumeration, so the planner scans all of fact_records at collector
-- scale. These per-fact_kind partial indexes' predicates bound the scan to
-- exactly one kind's active tuples, and their (scope_id, generation_id) leading
-- keys resolve the active-generation join straight from the index (index-only
-- when the heap is vacuum-fresh, a bounded index scan otherwise).
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_cve_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.cve'
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_affected_package_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.affected_package'
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_known_exploited_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.known_exploited'
      AND is_tombstone = FALSE;
-- #12445: the EPSS twin of the KEV scan anchor above, serving the readiness
-- read's unanchored exploitability arm. Migration 477 builds it concurrently.
CREATE INDEX IF NOT EXISTS fact_records_vulnerability_epss_active_scan_idx
    ON fact_records (
        scope_id,
        generation_id,
        fact_id ASC
    )
    WHERE fact_kind = 'vulnerability.epss_score'
      AND is_tombstone = FALSE;
-- #11492: canonical advisory_key and GHSA advisory_norm partial expression
-- indexes serving incremental advisory_catalog_rollup recomputation
-- (RecomputeKeysQuery and ExpandNormsFromActiveFactsSQL) in O(touched keys).
-- Migrations 376 and 377 build both concurrently on existing deployments.
CREATE INDEX IF NOT EXISTS fact_records_vuln_advisory_key_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'cve_id'), ''),
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package', 'vulnerability.known_exploited')
      AND is_tombstone = FALSE;
CREATE INDEX IF NOT EXISTS fact_records_vuln_ghsa_norm_active_idx
    ON fact_records (
        (UPPER(BTRIM(COALESCE(
            NULLIF(BTRIM(payload->>'advisory_id'), ''),
            NULLIF(BTRIM(payload->>'ghsa_id'), ''),
            NULLIF(BTRIM(payload->>'cve_id'), '')
        )))),
        fact_kind,
        scope_id,
        generation_id
    )
    WHERE fact_kind IN ('vulnerability.cve', 'vulnerability.affected_package')
      AND is_tombstone = FALSE
      AND LOWER(BTRIM(payload->>'source')) = 'ghsa';
`

const containerImageIdentityClaimEpochTriggerSchemaSQL = `    EXECUTE $ddl$
        CREATE OR REPLACE FUNCTION advance_container_image_identity_claim_epoch()
        RETURNS trigger
        LANGUAGE plpgsql
        AS $function$
        BEGIN
            IF NEW.container_image_identity_claim_epoch =
                OLD.container_image_identity_claim_epoch THEN
                IF OLD.container_image_identity_v2_required THEN
                    RAISE EXCEPTION USING
                        ERRCODE = '55000',
                        MESSAGE = 'legacy container image identity claim is incompatible with completed image_ref_v2 cutover';
                END IF;
                NEW.container_image_identity_claim_epoch :=
                    OLD.container_image_identity_claim_epoch + 1;
            ELSIF NEW.container_image_identity_claim_epoch <>
                OLD.container_image_identity_claim_epoch + 1 THEN
                RAISE EXCEPTION USING
                    ERRCODE = '55000',
                    MESSAGE = 'container image identity claim epoch must advance exactly once';
            END IF;
            RETURN NEW;
        END;
        $function$
    $ddl$;

    EXECUTE $ddl$
        CREATE TRIGGER fact_work_items_container_image_identity_claim_epoch_advance
        BEFORE UPDATE OF
            last_attempt_at,
            container_image_identity_claim_epoch
        ON fact_work_items
        FOR EACH ROW
        WHEN (
            OLD.domain = 'container_image_identity'
            AND NEW.container_image_identity_claim_epoch <>
                OLD.container_image_identity_claim_epoch + 1
        )
        EXECUTE FUNCTION advance_container_image_identity_claim_epoch()
    $ddl$;`

const supplyChainImpactForeignMemberTokensFunctionSQL = `
CREATE OR REPLACE FUNCTION eshu_sci_foreign_member_tokens_v4(p_fact_id text, p_payload jsonb) RETURNS text[]
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
  SELECT CASE jsonb_typeof(m.v)
    WHEN 'array' THEN (
      SELECT array_agg(DISTINCT o.b || ':' || (e #>> '{}'))
      FROM (SELECT p_payload->>'cve_id' AS c, p_payload->>'advisory_id' AS a,
                   strpos('0123456789abcdef', right(p_fact_id, 1))::text AS b) AS o,
           jsonb_array_elements(m.v) AS e
      WHERE jsonb_typeof(e) = 'string'
        AND octet_length(e #>> '{}') <= 1024
        AND (e #>> '{}') IS DISTINCT FROM o.c
        AND (e #>> '{}') IS DISTINCT FROM o.a)
    WHEN 'object' THEN (
      SELECT array_agg(DISTINCT o.b || ':' || k)
      FROM (SELECT p_payload->>'cve_id' AS c, p_payload->>'advisory_id' AS a,
                   strpos('0123456789abcdef', right(p_fact_id, 1))::text AS b) AS o,
           jsonb_object_keys(m.v) AS k
      WHERE octet_length(k) <= 1024
        AND k IS DISTINCT FROM o.c
        AND k IS DISTINCT FROM o.a)
    WHEN 'string' THEN (
      SELECT CASE WHEN octet_length(z.s) <= 1024
                   AND z.s IS DISTINCT FROM (p_payload->>'cve_id') AND z.s IS DISTINCT FROM (p_payload->>'advisory_id')
                  THEN ARRAY[strpos('0123456789abcdef', right(p_fact_id, 1))::text || ':' || z.s] END
      FROM (SELECT m.v #>> '{}' AS s) AS z)
  END
  FROM (SELECT p_payload #> '{provenance,advisory_group_members}' AS v) AS m
$$;
`

func (f *fakeExecQueryer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "exec:"+query)
	}
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "query:"+query)
	}
	call := newFakeQueryCall(query, args)
	f.queries = append(f.queries, call)
	args = call.args

	// Route the per-scope deferred backfill fact query to a scope-keyed response
	// when configured, independent of FIFO order (issue #3710). args[2] is the $3
	// scope_id parameter.
	if f.deferredFactsByScope != nil && query == backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		scopeID, _ := scopeIDFromDeferredFactArgs(args)
		return &queueFakeRows{rows: f.deferredFactsByScope[scopeID]}, nil
	}

	// The partition memo gate's batched lookup (issue #3624 Track 1 / B') always
	// resolves to "no memo rows" here, independent of FIFO order: existing
	// deferred-backfill fixtures model a fresh/bootstrap corpus with no prior
	// memo state, so every candidate partition is correctly a memo MISS and the
	// legacy full-load path this fake exercises is unaffected. A test that wants
	// to exercise a memo HIT constructs its own queryer instead of this shared
	// fake.
	if query == backfill.LookupDeferredBackfillPartitionMemosQuery {
		return &queueFakeRows{}, nil
	}

	// The #12701 remote-state reader scan answers "no reads" (see
	// remote_state_fakes_test.go).
	if isTerraformRemoteStateReaderScan(query) {
		return &queueFakeRows{}, nil
	}

	// The partition memo write's ArgoCD-bearing check (issue #3624 Track 1 / B')
	// always resolves to "no ArgoCD-bearing partitions" here, independent of
	// FIFO order: none of the shared fixture's facts carry an ArgoCD marker, so
	// every memo candidate is correctly non-ArgoCD-bearing and gets a memo row.
	// A test exercising the ArgoCD carve-out constructs its own queryer instead.
	if query == backfill.LookupArgoCDManifestScopeIndexQuery || query == backfill.ListArgoCDBearingPartitionsQuery {
		return &queueFakeRows{}, nil
	}

	// The version-1 key fallback probe (issue #10875) always resolves to zero
	// missing rows here, independent of FIFO order: fixtures model a corpus
	// whose sidecar state the loader path under test does not manage, so the
	// probe must not consume a scripted response staged for a later query.
	if query == backfill.DeferredRelationshipKeyFallbackProbeSQL {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// The open-retirement source-filter probe (issue #10822) resolves to
	// zero open retirements here, independent of FIFO order, for the same
	// reason as the fallback probe above.
	if query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// #11213 and #11215: a write whose rows-affected count falls short of the
	// attempt (fakeResult reports none, and ON CONFLICT DO NOTHING coalescing is
	// scripted the same way) runs one primary-key probe for a held row that
	// belongs to a different owner. The probe answers independent of FIFO order,
	// like the arms above, so it never consumes a response staged for a later
	// query: heldWorkItemRows when a test stages a collision, otherwise zero rows
	// (fixtures model no foreign owner).
	if query == reducerqueue.HeldWorkItemsQuery {
		return &queueFakeRows{rows: f.heldWorkItemRows}, nil
	}
	if strings.Contains(query, "JOIN fact_records AS f ON f.fact_id = t.fact_id") {
		return &queueFakeRows{}, nil
	}

	// #10876: the phase publish wakes parked phase_committed waits, on the
	// outer queryer when the caller passes no transaction. No waits are
	// parked in these fixtures, so the wake is a no-op (0, 0), independent
	// of FIFO order like the arms above: the wake must not consume a
	// scripted response staged for a later query. Matched by the
	// waiting-table name plus the reopen CTE so a genuinely unknown
	// statement still falls through to the error below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}

	// #11015: the projector Claim sweep wake lists parked generation_active
	// waits on terminal generations. No waits are parked in these fixtures,
	// so the probe answers zero keys, independent of FIFO order like the
	// arms above: it must not consume a scripted response staged for the
	// claim itself.
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}

	// The fan-in's under-lock generation re-read (backfill.LoadActiveGenerationForScope)
	// is answered from the SAME rows the fixture already staged for the
	// corpus-wide backfill.ActiveRepositoryGenerationsQuery below, rather than from the
	// FIFO queue. That is the honest answer for a fake: the fan-in's question is
	// "is this scope still on the generation the batch committed against", and
	// the fixture's staged active-generation rows are that corpus's answer. It
	// also keeps every existing deferred-backfill fixture working without
	// staging an extra per-partition response, which fixtures could not do
	// deterministically anyway now that publication fans out concurrently.
	if query == contentstore.StaleFingerprintEntityIDsSQL || query == contentstore.StaleFingerprintBandEntityIDsSQL {
		return &queueFakeRows{rows: f.staleFingerprintRows[query]}, nil
	}
	if query == contentstore.ListContentFilePathsSQL {
		return &queueFakeRows{rows: f.contentFilePathRows}, nil
	}

	if strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) {
		rows := f.stagedActiveGenerationRow(args)
		if len(rows) == 0 {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{rows[0][0], "active"}}}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) {
		return &queueFakeRows{rows: f.stagedActiveGenerationRow(args)}, nil
	}

	if len(f.queryResponses) == 0 {
		if strings.Contains(query, "SELECT (SELECT count(*) FROM done) AS matched") {
			// #10879 phase 1: terminal statements (ack, fail/dead-letter,
			// retry, batch terminals) report the main-table match count
			// through QueryContext instead of RowsAffected. Before the
			// lane every statement ran under ExecContext, where this
			// fake defaulted success, so an unstaged terminal statement
			// answers matched=1. Tests asserting rejection or a zero
			// match stage an explicit count response, which the FIFO
			// branch above serves first.
			return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
		}
		if query == reducerqueue.WaitingSatisfiedQuery {
			// #10876: the set-aside re-check on a fake with no staged
			// provider state answers unsatisfied: the wait parks and the
			// provider wake (or a staged live test) reopens it later.
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
		if isWorkflowCoordinatorStatusQuery(query) {
			return &queueFakeRows{}, nil
		}
		if query == semanticstore.SemanticExtractionObservabilityQuery ||
			query == semanticQueueDepthQuery ||
			query == semanticQueueOldestAgeQuery {
			return &queueFakeRows{}, nil
		}
		if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
			// Default: every fact_id in the batch is accepted (no fencing
			// conflict). Tests simulating a fenced-out fact_id stage an explicit
			// queryResponses entry instead.
			return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
		}
		if query == contentstore.UpdateSingleMetadataOnlyContentFileQuery {
			// Default: no stored row matches the incoming record, so the
			// metadata-only UPDATE touches nothing and the row falls through
			// to the guarded upsert. Tests simulating a lineage-only rewrite
			// stage an explicit queryResponses entry with the updated key.
			return &queueFakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}

	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	if query == backfill.ActiveRepositoryGenerationsQuery {
		// Remember the corpus's active generations so the fan-in's per-scope
		// re-read above can answer consistently with what the batches saw.
		f.stagedActiveGenerations = append(f.stagedActiveGenerations, rows.rows...)
	}

	return &rows, nil
}

// stagedActiveGenerationRow projects the (repo_id, scope_id, generation_id)
// rows a fixture staged for backfill.ActiveRepositoryGenerationsQuery down to the single
// generation column backfill.LoadActiveGenerationForScope scans, for the scope bound as
// $1. An unknown scope yields no rows, matching Postgres for a scope with no
// generation. The caller holds f.mu.
func (f *fakeExecQueryer) stagedActiveGenerationRow(args []any) [][]any {
	if len(args) == 0 {
		return nil
	}
	scopeID, ok := args[0].(string)
	if !ok {
		return nil
	}
	for _, row := range f.stagedActiveGenerations {
		if len(row) < 3 {
			continue
		}
		if rowScope, ok := row[1].(string); ok && rowScope == scopeID {
			return [][]any{{row[2]}}
		}
	}
	return nil
}

// scopeIDFromDeferredFactArgs extracts the $3 scope_id argument from a
// backfill.ListDeferredScopedRelationshipFactRecordsQuery call so the fake can route the
// per-scope deferred fact load to a scope-keyed response (issue #3710). The query
// parameter order is $1 LIKE terms, $2 repo_id values, $3 scope_id, $4
// generation_id.
func scopeIDFromDeferredFactArgs(args []any) (string, bool) {
	if len(args) < 3 {
		return "", false
	}
	scopeID, ok := args[2].(string)
	return scopeID, ok
}

func isWorkflowCoordinatorStatusQuery(query string) bool {
	return strings.Contains(query, "FROM collector_instances") ||
		strings.Contains(query, "FROM workflow_runs") ||
		strings.Contains(query, "FROM workflow_work_items") ||
		strings.Contains(query, "JOIN workflow_work_items") ||
		strings.Contains(query, "FROM workflow_run_completeness") ||
		strings.Contains(query, "FROM workflow_claims") ||
		strings.Contains(query, "FROM aws_scan_status") ||
		strings.Contains(query, "FROM collector_generation_dead_letters") ||
		isTerraformStateAdminQuery(query)
}

// isTerraformStateAdminQuery flags the optional tfstate admin status queries
// so existing fake queryers in this package can return empty rows for runtimes
// whose fixtures do not exercise tfstate evidence.
func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}

	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			value, ok := row[i].(sql.NullString)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullString", i, row[i])
			}
			*target = value
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		case *sql.NullInt64:
			value, ok := row[i].(sql.NullInt64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}

	r.index++
	return nil
}

// Err returns the staged iteration error, mirroring a driver error that
// surfaces only after some rows streamed (err, by contrast, fails the
// QueryContext call itself in the fake queryers).
func (r *queueFakeRows) Err() error { return r.rowErr }

func (r *queueFakeRows) Close() error { return nil }

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

func (database *supplyChainImpactRecordingDB) BeginReadOnlyRepeatableRead(ctx context.Context) (db.Transaction, error) {
	tx, err := database.SQLDB.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		return nil, err
	}
	return &supplyChainImpactRecordingTx{Transaction: tx, recorder: database}, nil
}

func (database *supplyChainImpactRecordingDB) record(query string, args []any) {
	database.mu.Lock()
	defer database.mu.Unlock()
	database.statements = append(database.statements, supplyChainImpactRecordedStatement{Query: query, Args: append([]any(nil), args...)})
}

func (database *supplyChainImpactRecordingDB) take() []supplyChainImpactRecordedStatement {
	database.mu.Lock()
	defer database.mu.Unlock()
	out := database.statements
	database.statements = nil
	return out
}

func (r *supplyChainImpactRoutingDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, fmt.Errorf("routing fake: query outside the snapshot transaction")
}

func (r *supplyChainImpactRoutingDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("routing fake: unexpected exec")
}

func (r *supplyChainImpactRoutingDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return &supplyChainImpactRoutingTx{db: r}, nil
}

func (r *supplyChainImpactRoutingDB) factRow(id string) []any {
	row := supplyChainImpactRoutedFactRow(id, r.facts[id])
	if payload, ok := r.payloads[id]; ok {
		row[15] = payload
	}
	return row
}

func (r *supplyChainImpactRoutingDB) labels() []string {
	out := make([]string, 0, len(r.calls))
	for _, call := range r.calls {
		out = append(out, call.Label)
	}
	return out
}

func (r *supplyChainImpactRoutingDB) callsFor(label string) []supplyChainImpactRoutedCall {
	var out []supplyChainImpactRoutedCall
	for _, call := range r.calls {
		if call.Label == label {
			out = append(out, call)
		}
	}
	return out
}

func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/pgshared.ColumnsPerFactRow)
	for off := 0; off < len(args); off += pgshared.ColumnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

func isTerraformRemoteStateReaderScan(query string) bool {
	return strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`)
}

func newFakeQueryCall(query string, args []any) fakeQueryCall {
	call := fakeQueryCall{query: query, args: args}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			call.args = args[1:]
		}
	}
	return call
}

const semanticQueueDepthQuery = `
SELECT 'semantic_extraction' AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
GROUP BY status
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain, status
ORDER BY queue, status
`

const semanticQueueOldestAgeQuery = `
SELECT 'semantic_extraction' AS queue,
       GREATEST(
         COALESCE(
           EXTRACT(
             EPOCH FROM (
               $1 - MIN(created_at)
                 FILTER (WHERE status IN ('pending', 'claimed', 'retrying')
                         AND provider_job = true)
             )
           ),
           0
         ),
         0
       ) AS oldest_age_seconds
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
HAVING COUNT(*) > 0
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       GREATEST(
         COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(created_at))), 0),
         0
       ) AS oldest_age_seconds
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain
HAVING COUNT(*) > 0
`

type supplyChainImpactRecordingTx struct {
	db.Transaction
	recorder *supplyChainImpactRecordingDB
}

// QueryContext records the statement before running it on the snapshot.
func (tx *supplyChainImpactRecordingTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	tx.recorder.record(query, args)
	return tx.Transaction.QueryContext(ctx, query, args...)
}

func supplyChainImpactRoutedFactRow(id, kind string) []any {
	return []any{
		id, "scope:" + id, "generation:" + id, kind, "stable:" + id, "1.0.0", "synthetic",
		int64(1), "reported", "synthetic", "source:" + id, "", "",
		time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC), false, []byte(`{"id":"` + id + `"}`),
	}
}

type supplyChainImpactRoutingTx struct{ db *supplyChainImpactRoutingDB }

func (tx *supplyChainImpactRoutingTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("routing fake: unexpected exec")
}

func (tx *supplyChainImpactRoutingTx) Commit() error   { tx.db.commits++; return nil }
func (tx *supplyChainImpactRoutingTx) Rollback() error { return nil }

func (tx *supplyChainImpactRoutingTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r := tx.db
	if len(r.calls) >= 2000 {
		return nil, fmt.Errorf("routing fake: exceeded max query count (%d); aborting runaway loop", len(r.calls))
	}
	switch query {
	case factimpact.ScopeResolutionSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "scope_resolution", Args: args})
		var rows [][]any
		for _, value := range args[0].([]string) {
			if pair, ok := r.scopes[value]; ok {
				rows = append(rows, []any{pair[0], pair[1]})
			}
		}
		return &fake.Rows{Data: rows}, nil
	case factimpact.PayloadPageSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "payload_page", Args: args})
		var rows [][]any
		for _, id := range args[0].([]string) {
			if r.missing[id] {
				continue
			}
			rows = append(rows, r.factRow(id))
		}
		return &fake.Rows{Data: rows}, nil
	case factimpact.PayloadPageOrderedSQL:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "payload_page_ordered", Args: args})
		ids := slices.Clone(args[0].([]string))
		slices.SortFunc(ids, func(a, b string) int { return bytes.Compare([]byte(a), []byte(b)) })
		if r.misorderOrdered {
			slices.Reverse(ids)
		}
		var rows [][]any
		for _, id := range ids {
			if r.missing[id] {
				continue
			}
			rows = append(rows, r.factRow(id))
		}
		return &fake.Rows{Data: rows}, nil
	case active.ListCurrentContainerImageIdentitySupportFactsQuery:
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: "identity", Args: args})
		cursor, limit := args[5].(string), args[6].(int)
		var rows [][]any
		for _, id := range r.identity {
			if (cursor == "" || id > cursor) && len(rows) < limit {
				rows = append(rows, supplyChainImpactRoutedFactRow(id, supplyChainImpactContainerImageIdentityFactKind))
			}
		}
		return &fake.Rows{Data: rows}, nil
	}
	for _, branch := range factimpact.Branches() {
		if branch.SQL != query {
			continue
		}
		if len(args) != len(branch.Params) {
			return nil, fmt.Errorf("routing fake: branch %s bound %d args for %d params", branch.Name, len(args), len(branch.Params))
		}
		r.calls = append(r.calls, supplyChainImpactRoutedCall{Label: branch.Name, Args: args})
		var rows [][]any
		if kind, ok := r.branchRowsPerEntry[branch.Name]; ok {
			for _, entry := range args[0].([]string) {
				rows = append(rows, []any{entry, kind})
			}
		}
		for _, row := range r.branchRows[branch.Name] {
			rows = append(rows, []any{row[0], row[1]})
		}
		return &fake.Rows{Data: rows}, nil
	}
	return nil, fmt.Errorf("routing fake: unrouted statement:\n%s", query)
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(
	_ context.Context,
) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeReadOnlyRepeatableReadTransaction{parent: f}, nil
}

type fakeReadOnlyRepeatableReadTransaction struct {
	parent *fakeExecQueryer
}

func (tx *fakeReadOnlyRepeatableReadTransaction) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionQueryCalls++
	tx.parent.mu.Unlock()
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionExecCalls++
	tx.parent.mu.Unlock()
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Commit() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionCommitCalls++
	return tx.parent.transactionCommitErr
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Rollback() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionRollbackCalls++
	return tx.parent.transactionRollbackErr
}

type execQueryerWithoutReadSnapshot struct {
	db.ExecQueryer
}

var _ db.ExecQueryer = execQueryerWithoutReadSnapshot{}

func openActiveCodeCallSymbolContentSchema(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the real-Postgres loader proof")
	}
	ctx := context.Background()
	database, schemaName := openFactCrossBatchFencingSchema(t, ctx, dsn)
	// content_store creates pg_trgm, which lives in public when another schema
	// installed it first, so keep public on the path for its operator classes.
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("apply content_store schema: %v", err)
	}
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("apply content_files_generation_id migration: %v", err)
	}
	// The manifest reads compare write-start markers (#8243), so the schema
	// carries migration 149's projection_write_started_at.
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("apply projection_write_started_at migration: %v", err)
	}
	// The row-1 reader routes through the delta overlay (#10003), whose
	// targets lookup reads the delta baseline/union-base commits, so the
	// schema carries migrations 148 and 210 for those columns.
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("apply delta_baseline_commit_sha migration: %v", err)
	}
	if err := execBaselineForTest(ctx, database); err != nil {
		t.Fatalf("apply delta_union_base_commit_sha migration: %v", err)
	}
	return ctx, database
}

func seedActiveCodeCallSymbolRepositoryScope(t *testing.T, ctx context.Context, database db.Executor, scopeID, sourceKey, generationID string, observedAt time.Time) {
	t.Helper()
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ($1, 'repository', 'git', $2, 'git', $1, $4, $4, 'active', $3)`, scopeID, sourceKey, generationID, observedAt); err != nil {
		t.Fatalf("insert scope %q: %v", scopeID, err)
	}
	// Both generations carry activated_at, matching production: the stale row
	// is an ex-active generation, and Ack stamps activated_at on activation.
	// Tests that need dirt tag a manifest with a never-activated generation
	// (or leave it NULL/dangling), or pair no manifest with a pending
	// generation for the manifest-less leg: under the #7760 tag rule the
	// tag's activated_at decides, never the manifest's age, so a manifest
	// newer than the activation still reads clean when its tag activated.
	for _, generation := range []struct {
		id          string
		status      string
		activatedAt time.Time
	}{{generationID, "active", observedAt.Add(time.Minute)}, {generationID + "-stale", "superseded", observedAt.Add(-time.Hour)}} {
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at
) VALUES ($1, $2, 'snapshot', $3, $3, $4, $5)`, generation.id, scopeID, observedAt, generation.status, generation.activatedAt); err != nil {
			t.Fatalf("insert generation %q: %v", generation.id, err)
		}
	}
}
