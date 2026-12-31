// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ingestion

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func openReducerFairnessClaimerDB(t *testing.T, _ context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openReducerFairnessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute, template)
	target, err := postgresproof.WithDatabase(admin, currentProofDatabase(ctx, t, database))
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

func applyQueueTestBootstrap(ctx context.Context, exec db.Executor) error {
	schema, ok := queueTestBootstrapCurrentSchema(ctx, exec)
	skipPublicOnly := ok && schema != "" && schema != "public"
	for _, def := range migrations.BootstrapDefinitions() {
		if skipPublicOnly && def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func currentProofDatabase(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	return database
}

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(pgshared.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var schema string
		if err := queryer.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(db.Queryer); ok {
		rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
		if err != nil {
			return "", false
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return "", false
		}
		var schema string
		if err := rows.Scan(&schema); err != nil || rows.Err() != nil {
			return "", false
		}
		return schema, true
	}
	return "", false
}

func openIsolatedBootstrapSchema(t *testing.T, dsn, optIn, prefix string) *sql.DB {
	t.Helper()
	_ = prefix
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		if err := applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database}); err != nil {
			return fmt.Errorf("apply bootstrap schema: %w", err)
		}
		return nil
	})
	return database
}

func disposableAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	return postgresproof.DisposableAdminDSN(t, dsn)
}

func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

func liveCount(t *testing.T, ctx context.Context, database *sql.DB, query string, args ...any) int64 {
	t.Helper()
	var count int64
	if err := database.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return count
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

func baselineSQLForTest() string {
	return strings.Join(baselineStatementsForTest(), "\n")
}

func baselineSeedSQLForTest() (string, error) {
	const marker = "-- Seed rows (reference/singleton census, C10 bucket 1)."
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			idx := strings.Index(def.SQL, marker)
			if idx < 0 {
				return "", fmt.Errorf("baseline %s missing seed marker %q", def.Path, marker)
			}
			return def.SQL[idx:], nil
		}
	}
	return "", fmt.Errorf("baseline definition %s not found", migrations.BaselinePath)
}

func execBaselineForTest(ctx context.Context, exec db.Executor) error {
	if q, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var currentSchema string
		if err := q.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err == nil && currentSchema != "" {
			_, _ = exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public")
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

var (
	pooledBaselineMu      sync.Mutex
	pooledBaselineSchemas = map[string][]string{}
	pooledBaselineSeq     atomic.Int64
)

func acquirePooledBaselineSchema(t *testing.T, sqlDB *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	var dbName string
	if err := sqlDB.QueryRowContext(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		t.Fatalf("query current_database: %v", err)
	}

	var schemaName string
	pooledBaselineMu.Lock()
	if free := pooledBaselineSchemas[dbName]; len(free) > 0 {
		schemaName = free[len(free)-1]
		pooledBaselineSchemas[dbName] = free[:len(free)-1]
	}
	pooledBaselineMu.Unlock()

	if schemaName == "" {
		schemaName = fmt.Sprintf("liveness_proof_pool_%d", pooledBaselineSeq.Add(1))
		if _, err := sqlDB.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
			t.Fatalf("create proof schema: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		if err := execBaselineForTest(ctx, sqlDB); err != nil {
			t.Fatalf("apply baseline: %v", err)
		}
	} else {
		if _, err := sqlDB.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
			t.Fatalf("set search_path: %v", err)
		}
		var truncateSQL string
		if err := sqlDB.QueryRowContext(ctx, `
SELECT COALESCE(
	'TRUNCATE TABLE ' || string_agg(format('%I.%I', n.nspname, c.relname), ', ') || ' RESTART IDENTITY CASCADE',
	''
)
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
  AND c.relname <> 'eshu_schema_migrations'`, schemaName).Scan(&truncateSQL); err != nil {
			t.Fatalf("build truncate statement: %v", err)
		}
		if truncateSQL != "" {
			if _, err := sqlDB.ExecContext(ctx, truncateSQL); err != nil {
				t.Fatalf("truncate pooled proof schema: %v", err)
			}
		}
		seedSQL, err := baselineSeedSQLForTest()
		if err != nil {
			t.Fatalf("load baseline seed sql: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("re-seed pooled proof schema: %v", err)
		}
	}

	t.Cleanup(func() {
		if t.Failed() {
			_, _ = sqlDB.ExecContext(context.Background(), "DROP SCHEMA IF EXISTS "+schemaName+" CASCADE")
			return
		}
		pooledBaselineMu.Lock()
		pooledBaselineSchemas[dbName] = append(pooledBaselineSchemas[dbName], schemaName)
		pooledBaselineMu.Unlock()
	})
	return schemaName
}

func openLivenessProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func provisionLivenessSchema(t *testing.T, db *sql.DB, seedSQL string) {
	t.Helper()
	ctx := context.Background()
	acquirePooledBaselineSchema(t, db)
	if seedSQL != "" {
		if _, err := db.ExecContext(ctx, seedSQL); err != nil {
			t.Fatalf("seed proof data: %v", err)
		}
	}
}

var (
	planSeqScanRowsPattern     = regexp.MustCompile(`rows=([0-9]+(?:\.[0-9]+)?) loops=`)
	planSeqScanRelationPattern = regexp.MustCompile(`Seq Scan on (\S+)`)
)

func planSeqScansOwnedLeafOrRowReturningSibling(plan string, ownedLeaves ...string) bool {
	owned := make(map[string]bool, len(ownedLeaves))
	for _, leaf := range ownedLeaves {
		owned[leaf] = true
	}
	for line := range strings.Lines(plan) {
		if !strings.Contains(line, "Seq Scan on fact_records") {
			continue
		}
		if strings.Contains(line, "never executed") {
			continue
		}
		if match := planSeqScanRelationPattern.FindStringSubmatch(line); len(match) == 2 && owned[match[1]] {
			return true
		}
		match := planSeqScanRowsPattern.FindStringSubmatch(line)
		if len(match) != 2 {
			return true
		}
		rows, err := strconv.ParseFloat(match[1], 64)
		if err != nil || rows > 0 {
			return true
		}
	}
	return false
}

var allEightFactRecordPartitions = []string{
	"code", "documentation", "cloud_infra", "identity_secrets",
	"kubernetes_runtime", "supply_chain", "operations", "reducer_derived",
}

func assertAllEightFactRecordPartitionsMatchesCanonical(t *testing.T) {
	t.Helper()
	distinct := make(map[string]struct{}, len(allEightFactRecordPartitions))
	for _, family := range facts.AllFactKindDomainFamilies() {
		distinct[string(family)] = struct{}{}
	}
	got := make([]string, 0, len(distinct))
	for family := range distinct {
		got = append(got, family)
	}
	slices.Sort(got)

	want := slices.Clone(allEightFactRecordPartitions)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("allEightFactRecordPartitions = %v does not match distinct facts.AllFactKindDomainFamilies() = %v", want, got)
	}
}

const (
	awsCarryScopeID           = "aws:123456789012:us-east-1"
	awsCarryComponentID       = "collector-aws-cloud"
	awsCarryRegion            = "us-east-1"
	fingerprintGateLeaseOwner = "fingerprint-gate-proof-worker"
)

func awsCarryEnvelope(generationID string, fact sdkcollector.Fact) facts.Envelope {
	return factenvelope.InternalFromSDKFact(fact, factenvelope.InternalEnvelopeOptions{
		ComponentID: awsCarryComponentID, ScopeID: awsCarryScopeID, GenerationID: generationID,
		CollectorKind: string(scope.CollectorAWS), FencingToken: 7,
	})
}

func awsCarryResource(generationID, service, key string, observedAt time.Time) facts.Envelope {
	payload := map[string]any{
		"account_id": "123456789012", "region": awsCarryRegion, "service_kind": service,
		"arn": "arn:aws:" + service + ":" + awsCarryRegion + ":123456789012:" + key, "resource_id": key,
		"size_bytes": 12345678901234567,
	}
	resourceTypes := map[string]string{
		"guardduty":  "aws_guardduty_detector",
		"inspector2": "aws_inspector2_account",
		"s3":         "aws_s3_bucket",
	}
	if resourceType, ok := resourceTypes[service]; ok {
		payload["resource_type"] = resourceType
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_resource", SchemaVersion: "1.0.0", StableKey: key,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: key, URI: "aws://" + service, RecordID: key},
		Payload:   payload,
	})
}

func awsCarryWarningWithClaimRegions(
	t *testing.T, generationID, service, region, errorClass string, claimRegions []string, observedAt time.Time,
) facts.Envelope {
	t.Helper()
	svc, class := service, errorClass
	attrs := map[string]any{"operation": "Load", "resource": "region:" + region, "effect": "loader-failed"}
	if claimRegions != nil {
		attrs["claim_regions"] = claimRegions
	}
	payload, err := factschema.EncodeAWSWarning(awsv1.Warning{
		AccountID: "123456789012", Region: region, ServiceKind: &svc,
		WarningKind: "loader_failed", ErrorClass: &class,
		Attributes: attrs,
	})
	if err != nil {
		t.Fatalf("encode warning: %v", err)
	}
	return awsCarryEnvelope(generationID, sdkcollector.Fact{
		Kind: "aws_warning", SchemaVersion: "1.0.0", StableKey: "warn:" + service + ":" + region,
		SourceConfidence: sdkcollector.SourceConfidenceReported, ObservedAt: observedAt,
		SourceRef: sdkcollector.SourceRef{SourceSystem: "aws", FactKey: "warn:" + service, RecordID: service + ":" + region},
		Payload:   payload,
	})
}

func workItemReplayBit(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) bool {
	t.Helper()
	var bit bool
	if err := db.QueryRowContext(ctx,
		`SELECT cross_scope_replay_required FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(&bit); err != nil {
		t.Fatalf("read replay bit for %s: %v", workItemID, err)
	}
	return bit
}

func claimFingerprintGateItem(
	t *testing.T, ctx context.Context, db *sql.DB,
	workItemID, scopeID, genID string, domain reducercontract.Domain, claimedAt time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    lease_owner, claim_until, last_attempt_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'running', 1, $5, clock_timestamp() + interval '1 hour', $6, '{}'::jsonb, $6, $6)
ON CONFLICT (work_item_id) DO UPDATE
SET status = 'running', attempt_count = fact_work_items.attempt_count + 1,
    lease_owner = EXCLUDED.lease_owner, claim_until = EXCLUDED.claim_until,
    last_attempt_at = EXCLUDED.last_attempt_at, updated_at = EXCLUDED.updated_at`,
		workItemID, scopeID, genID, string(domain), fingerprintGateLeaseOwner, claimedAt); err != nil {
		t.Fatalf("claim %s: %v", workItemID, err)
	}
}

func ingestionTxLockSplitProofDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #4451 ingestion TX/lock-split live Postgres proof")
	}
	return dsn
}

func openIngestionTxLockSplitProofSchema(t *testing.T, dsn string) (*sql.DB, string) {
	t.Helper()
	schemaName := fmt.Sprintf("ingestion_tx_lock_split_proof_%d", time.Now().UnixNano())
	ctx := context.Background()
	db := openIngestionTxLockSplitProofSchemaConn(t, ctx, dsn, schemaName)
	postgresproof.InstallTrigramExtension(ctx, t, db)
	if _, err := db.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	})
	if err := applyQueueTestBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply bootstrap schema: %v", err)
	}
	return db, schemaName
}

func openIngestionTxLockSplitProofSchemaConn(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	config.RuntimeParams["search_path"] = schemaName + ", public"
	db := stdlib.OpenDB(*config)
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}
	return db
}

func openIngestionTxLockSplitProofClaimerDB(t *testing.T, ctx context.Context, dsn, schemaName string) *sql.DB {
	t.Helper()
	return openIngestionTxLockSplitProofSchemaConn(t, ctx, dsn, schemaName)
}
