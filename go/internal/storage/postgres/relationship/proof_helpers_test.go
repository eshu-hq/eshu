// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	crossrepoprotocol "github.com/eshu-hq/eshu/go/internal/contract/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const fingerprintGateLeaseOwner = "fingerprint-gate-proof-worker"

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
	schema := ""
	switch q := exec.(type) {
	case interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}:
		_ = q.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema)
	case db.Queryer:
		if rows, err := q.QueryContext(ctx, `SELECT current_schema()`); err == nil {
			if rows.Next() {
				_ = rows.Scan(&schema)
			}
			_ = rows.Close()
		}
	}
	skipPublicOnly := schema != "" && schema != "public"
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
	var dbName string
	if err := database.QueryRowContext(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	target, err := postgresproof.WithDatabase(admin, dbName)
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func openReducerFairnessClaimerDB(t *testing.T, _ context.Context, targetDSN string) *sql.DB {
	t.Helper()
	database, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func newDeltaUnionTestInstruments(t *testing.T) (*telemetry.Instruments, *metric.ManualReader) {
	t.Helper()
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func logExplainAnalyzeBuffers(t *testing.T, ctx context.Context, db *sql.DB, label, query string, args ...any) {
	t.Helper()
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN ANALYZE %s: %v", label, err)
	}
	defer func() { _ = rows.Close() }()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN %s: %v", label, err)
		}
		lines = append(lines, line)
	}
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s:\n%s", label, strings.Join(lines, "\n"))
}

type reducerFairnessWorkItem struct {
	workItemID     string
	scopeID        string
	generationID   string
	domain         string
	conflictDomain string
	conflictKey    string
	sourceSystem   string
	updatedAt      time.Time
}

func insertReducerFairnessWorkItem(t *testing.T, ctx context.Context, db *sql.DB, item reducerFairnessWorkItem) {
	t.Helper()
	sourceSystem := strings.TrimSpace(item.sourceSystem)
	if sourceSystem == "" {
		sourceSystem = "aws"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1::text, $2, $3, 'reducer', $4, $5, $6, 'pending', 0,
    jsonb_build_object('entity_key', $1::text, 'reason', 'fairness', 'fact_id', $1::text, 'source_system', $7::text),
    $8, $8)`,
		item.workItemID, item.scopeID, item.generationID, item.domain,
		item.conflictDomain, item.conflictKey, sourceSystem, item.updatedAt); err != nil {
		t.Fatalf("insert fairness work item %q: %v", item.workItemID, err)
	}
}

func addOwnGateItem(t *testing.T, ctx context.Context, db *sql.DB, id, scopeID, genID string, domain reducercontract.Domain, at time.Time) {
	t.Helper()
	insertReducerFairnessWorkItem(t, ctx, db, reducerFairnessWorkItem{
		workItemID: id, scopeID: scopeID, generationID: genID, domain: string(domain),
		conflictDomain: "scope", conflictKey: id, sourceSystem: "git", updatedAt: at,
	})
}

func newOwnGateQueue(db *sql.DB, clock *time.Time, domains ...reducercontract.Domain) reducerqueue.ReducerQueue {
	queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, "own-gate-7597", 5*time.Minute)
	queue.RetryDelay = 30 * time.Second
	queue.MaxRetryDelay = time.Hour
	queue.JitterFraction = 0.1
	queue.MaxAttempts = 3
	queue.ClaimDomains = domains
	queue.Now = func() time.Time { return *clock }
	return queue
}

func seedOwnGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, genID, at, "active")
}

func addOwnGateGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string, at time.Time, status string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload)
VALUES ($1, $2, 'snapshot', 'x', $3, $3, $4, $3, NULL, '{}'::jsonb)`, genID, scopeID, at, status); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
}

func seedContainerImageIdentityAckScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)`, scopeID); err != nil {
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
}

func seedContainerImageIdentityAckGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
	}
}

type fingerprintGateScope struct {
	scopeID string
	genID   string
	repoID  string
}

type fingerprintGateClaim struct {
	workItemID string
	claimedAt  time.Time
}

type fingerprintGateWorld struct {
	a, b, c fingerprintGateScope
	at      time.Time
}

func seedFingerprintGateScope(t *testing.T, ctx context.Context, db *sql.DB, scope fingerprintGateScope) {
	t.Helper()
	seedContainerImageIdentityAckScope(t, ctx, db, scope.scopeID)
	advanceFingerprintGateScopeGeneration(t, ctx, db, scope.scopeID, scope.genID)
}

func advanceFingerprintGateScopeGeneration(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations SET status = 'superseded', superseded_at = clock_timestamp()
WHERE scope_id = $1 AND status = 'active'`, scopeID); err != nil {
		t.Fatalf("supersede active generation of %s: %v", scopeID, err)
	}
	seedContainerImageIdentityAckGeneration(t, ctx, db, scopeID, genID)
	if _, err := db.ExecContext(ctx,
		`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
		t.Fatalf("point scope %s at generation %s: %v", scopeID, genID, err)
	}
	if err := NewRelationshipStore(pgshared.SQLDB{DB: db}).ActivateResolutionGeneration(ctx, genID, scopeID); err != nil {
		t.Fatalf("activate relationship generation %s: %v", genID, err)
	}
}

func upsertFingerprintGateDeploysFrom(t *testing.T, ctx context.Context, db *sql.DB, generationID, sourceRepo, targetRepo string) {
	t.Helper()
	_, err := NewRelationshipStore(pgshared.SQLDB{DB: db}).UpsertResolved(ctx, generationID, []relationships.ResolvedRelationship{{
		SourceRepoID:     sourceRepo,
		TargetRepoID:     targetRepo,
		SourceEntityID:   "entity:" + sourceRepo,
		TargetEntityID:   "entity:" + targetRepo,
		RelationshipType: relationships.RelDeploysFrom,
		Confidence:       0.95,
		EvidenceCount:    1,
		Rationale:        "fingerprint gate proof",
		ResolutionSource: relationships.ResolutionSourceInferred,
	}})
	if err != nil {
		t.Fatalf("upsert resolved %s -> %s into %s: %v", sourceRepo, targetRepo, generationID, err)
	}
}

func claimFingerprintGateItem(
	t *testing.T, ctx context.Context, db *sql.DB,
	workItemID, scopeID, genID string, domain reducercontract.Domain, claimedAt time.Time,
) fingerprintGateClaim {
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
	return fingerprintGateClaim{workItemID: workItemID, claimedAt: claimedAt}
}

func readFingerprintGateInput(t *testing.T, ctx context.Context, db *sql.DB, repoIDs []string) reducercontract.ResolvedReadFingerprint {
	t.Helper()
	_, complete, fingerprint, err := NewRelationshipStore(pgshared.SQLDB{DB: db}).
		GetFingerprintedResolvedRelationshipsForReposWithCorpusFence(ctx, repoIDs)
	if err != nil {
		t.Fatalf("fenced resolved read for %v: %v", repoIDs, err)
	}
	if !complete {
		t.Fatalf("fenced resolved read for %v: corpus fence incomplete, fixture must keep it complete", repoIDs)
	}
	return fingerprint
}

func recordFingerprintGateInput(
	ctx context.Context, db *sql.DB, claim fingerprintGateClaim, fingerprint reducercontract.ResolvedReadFingerprint,
) error {
	return NewRelationshipStore(pgshared.SQLDB{DB: db}).
		RecordDeployableUnitReopenFingerprint(ctx, claim.workItemID, claim.claimedAt, fingerprint)
}

func ackFingerprintGateItem(t *testing.T, ctx context.Context, db *sql.DB, workItemID string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE fact_work_items
SET status = 'succeeded', lease_owner = NULL, claim_until = NULL, updated_at = $2
WHERE work_item_id = $1`, workItemID, at); err != nil {
		t.Fatalf("ack %s: %v", workItemID, err)
	}
}

func succeedFingerprintGateItem(
	t *testing.T, ctx context.Context, db *sql.DB,
	workItemID string, scope fingerprintGateScope, repoIDs []string, at time.Time,
) {
	t.Helper()
	claim := claimFingerprintGateItem(t, ctx, db, workItemID, scope.scopeID, scope.genID,
		reducer.DomainDeployableUnitCorrelation, at)
	if err := recordFingerprintGateInput(ctx, db, claim, readFingerprintGateInput(t, ctx, db, repoIDs)); err != nil {
		t.Fatalf("record fingerprint for %s: %v", workItemID, err)
	}
	ackFingerprintGateItem(t, ctx, db, workItemID, at)
}

func seedFingerprintGateWorld(t *testing.T, ctx context.Context, db *sql.DB) fingerprintGateWorld {
	t.Helper()
	w := fingerprintGateWorld{
		a:  fingerprintGateScope{scopeID: "git:8283-a", genID: "gen-a-1", repoID: "repo-a"},
		b:  fingerprintGateScope{scopeID: "git:8283-b", genID: "gen-b-1", repoID: "repo-b"},
		c:  fingerprintGateScope{scopeID: "git:8283-c", genID: "gen-c-1", repoID: "repo-c"},
		at: time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour),
	}
	for _, scope := range []fingerprintGateScope{w.a, w.b, w.c} {
		seedFingerprintGateScope(t, ctx, db, scope)
	}
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.b.genID, "repo-b", "repo-a")
	upsertFingerprintGateDeploysFrom(t, ctx, db, w.c.genID, "repo-c", "repo-z")
	succeedFingerprintGateItem(t, ctx, db, "duc-a", w.a, []string{"repo-a"}, w.at)
	succeedFingerprintGateItem(t, ctx, db, "duc-c", w.c, []string{"repo-c"}, w.at)
	return w
}

func runFingerprintGatePass(t *testing.T, ctx context.Context, db *sql.DB, at time.Time) metricdata.ResourceMetrics {
	t.Helper()
	inst, reader := newDeltaUnionTestInstruments(t)
	store := pgingestion.NewIngestionStore(pgshared.SQLDB{DB: db})
	store.Now = func() time.Time { return at }
	if err := store.RunDeferredRelationshipMaintenance(ctx, nil, inst); err != nil {
		t.Fatalf("RunDeferredRelationshipMaintenance() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	return rm
}

type fakeResultWithRowsAffected struct {
	rowsAffected int64
}

func (r fakeResultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }

type recordingRows struct{}

func (r *recordingRows) Next() bool        { return false }
func (r *recordingRows) Scan(...any) error { return nil }
func (r *recordingRows) Err() error        { return nil }
func (r *recordingRows) Close() error      { return nil }

type waitingWakeCountRows struct {
	reopened, cleared int64
	done              bool
}

func (r *waitingWakeCountRows) Next() bool   { ok := !r.done; r.done = true; return ok }
func (r *waitingWakeCountRows) Err() error   { return nil }
func (r *waitingWakeCountRows) Close() error { return nil }
func (r *waitingWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	*dest[1].(*int64) = r.cleared
	return nil
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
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

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

func readProducerTerminalRow(t *testing.T, ctx context.Context, db *sql.DB, id string) (string, string, string, int, time.Time) {
	t.Helper()
	var status string
	var class, message sql.NullString
	var attempts int
	var visible sql.NullTime
	if err := db.QueryRowContext(ctx, `SELECT status, failure_class, failure_message, attempt_count, visible_at
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&status, &class, &message, &attempts, &visible); err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	return status, class.String, message.String, attempts, visible.Time
}

type producerTerminalFactLoader struct{}

func (producerTerminalFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	now := time.Now().UTC()
	return []facts.Envelope{
		{
			FactID: "fact-repo", FactKind: "repository", ObservedAt: now,
			Payload: map[string]any{"graph_id": "repo-edge-api", "name": "edge-api"},
		},
		{FactID: "fact-file", FactKind: "file", ObservedAt: now, Payload: map[string]any{
			"repo_id": "repo-edge-api", "language": "dockerfile", "relative_path": "Dockerfile",
			"parsed_file_data": map[string]any{"dockerfile_stages": []any{map[string]any{"name": "runtime"}}},
		}},
	}, nil
}

type ownGateConsumer struct {
	domain reducercontract.Domain
	run    func(context.Context, reducercontract.Intent) error
}

func consumerFor(database *sql.DB, domain reducercontract.Domain) ownGateConsumer {
	if domain != reducer.DomainWorkloadMaterialization {
		panic("unknown own-gate consumer " + string(domain))
	}
	store := NewRelationshipStore(pgshared.SQLDB{DB: database})
	active := NewRelationshipGenerationActiveLookup(store)
	wm := correlation.CorrelatedWorkloadProjectionInputLoader{
		FactLoader:             producerTerminalFactLoader{},
		ResolvedLoader:         store,
		ResolutionActiveLookup: active,
		ResolutionProducerLookup: func(context.Context, string, string) (crossrepoprotocol.ProducerState, error) {
			return crossrepoprotocol.ProducerState{}, nil
		},
	}
	return ownGateConsumer{
		domain: reducer.DomainWorkloadMaterialization,
		run: func(ctx context.Context, intent reducercontract.Intent) error {
			_, err := wm.LoadWorkloadProjectionScopeInputs(ctx, intent)
			return err
		},
	}
}

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

type zeroRowsResult struct{}

func (zeroRowsResult) LastInsertId() (int64, error) { return 0, nil }
func (zeroRowsResult) RowsAffected() (int64, error) { return 0, nil }

type proofResult struct{}

func (proofResult) LastInsertId() (int64, error) { return 0, nil }
func (proofResult) RowsAffected() (int64, error) { return 1, nil }

type rowsAffectedResult = fakeResultWithRowsAffected

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query string
	args  []any
}

type fakeExecQueryer struct {
	mu             sync.Mutex
	execs          []fakeExecCall
	execErrors     []error
	execResults    []sql.Result
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if len(f.queryResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	next := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if next.err != nil {
		return nil, next.err
	}
	return &next, nil
}

type fakeBeginnerExecQueryer struct {
	fakeExecQueryer
	beginErr   error
	commitErr  error
	committed  bool
	rolledBack bool
}

func (f *fakeBeginnerExecQueryer) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeTransaction{owner: f}, nil
}

type fakeTransaction struct {
	owner *fakeBeginnerExecQueryer
}

func (tx *fakeTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.owner.ExecContext(ctx, query, args...)
}

func (tx *fakeTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.owner.QueryContext(ctx, query, args...)
}

func (tx *fakeTransaction) Commit() error {
	if tx.owner.commitErr != nil {
		return tx.owner.commitErr
	}
	tx.owner.committed = true
	return nil
}

func (tx *fakeTransaction) Rollback() error {
	tx.owner.rolledBack = true
	return nil
}

func stripSQLComments(sqlText string) string {
	out := []byte(sqlText)
	for i := 0; i < len(out); i++ {
		if end, quoted := ddlQuotedEnd(sqlText, i); quoted {
			i = end - 1
			continue
		}
		switch {
		case out[i] == '-' && i+1 < len(out) && out[i+1] == '-':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(string(out[i+2:]), "*/")
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		}
	}
	return string(out)
}

func ddlQuotedEnd(s string, i int) (end int, quoted bool) {
	delim := ""
	switch s[i] {
	case '\'', '"':
		delim = s[i : i+1]
	case '$':
		tag, ok := dollarQuoteTag(s, i)
		if !ok {
			return 0, false
		}
		delim = tag
	default:
		return 0, false
	}
	stop := strings.Index(s[i+len(delim):], delim)
	if stop < 0 {
		return len(s), true
	}
	return i + len(delim) + stop + len(delim), true
}

func dollarQuoteTag(s string, i int) (string, bool) {
	if i > 0 && (ddlIdentByte(s[i-1]) || s[i-1] == '$') {
		return "", false
	}
	j := i + 1
	if j < len(s) && ddlIdentByte(s[j]) && (s[j] < '0' || s[j] > '9') {
		for j < len(s) && ddlIdentByte(s[j]) {
			j++
		}
	}
	if j >= len(s) || s[j] != '$' {
		return "", false
	}
	return s[i : j+1], true
}

func ddlIdentByte(b byte) bool {
	return b == '_' || b >= 0x80 || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func seedSucceededReopenWorkItem(t *testing.T, ctx context.Context, db *sql.DB,
	workItemID, scopeID, genID, domain string, at time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items
  (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', $4, 'succeeded', '{}'::jsonb, $5, $5)`,
		workItemID, scopeID, genID, domain, at); err != nil {
		t.Fatalf("seed succeeded %s work item %q: %v", domain, workItemID, err)
	}
}

func workItemStatus(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		"SELECT status FROM fact_work_items WHERE work_item_id = $1", workItemID).Scan(&status); err != nil {
		t.Fatalf("read status for work item %q: %v", workItemID, err)
	}
	return status
}

func persistReplaceResolutionLive[Row any](
	ctx context.Context,
	store *RelationshipStore,
	req crossrepoprotocol.RepoDependencyGenerationReplace[Row],
) (crossrepoprotocol.ResolvedUpsertResult, error) {
	if store == nil {
		return crossrepoprotocol.ResolvedUpsertResult{}, nil
	}
	if err := store.UpsertCandidates(ctx, req.GenerationID, req.Candidates); err != nil {
		return crossrepoprotocol.ResolvedUpsertResult{}, err
	}
	return store.UpsertResolved(ctx, req.GenerationID, req.Resolved)
}

func newEnqueueInstruments(t *testing.T) (*telemetry.Instruments, metric.Reader) {
	t.Helper()
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func assertCounterPresentWithLabels(t *testing.T, rm metricdata.ResourceMetrics, name string, want map[string]string) {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				match := true
				for wantKey, wantVal := range want {
					gotVal, ok := dp.Attributes.Value(attribute.Key(wantKey))
					if !ok || gotVal.AsString() != wantVal {
						match = false
						break
					}
				}
				if match {
					return
				}
			}
		}
	}
	t.Fatalf("counter %q absent or missing labels %v in collected metrics", name, want)
}
