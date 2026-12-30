// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type reprojectProof struct {
	t      *testing.T
	dsn    string
	db     *sql.DB
	store  pgingestion.IngestionStore
	scope  scope.IngestionScope
	clock  time.Time
	facts  int
	schema string
	// priorSeen records, per projected generation in claim order, whether the
	// claim reported a prior generation (false means a first-generation
	// projection that skips canonical retraction).
	priorSeen []bool
}

func (p *reprojectProof) generation(id, hint, sha, reason string) scope.ScopeGeneration {
	p.clock = p.clock.Add(time.Minute)
	return scope.ScopeGeneration{
		GenerationID: id, ScopeID: p.scope.ScopeID, ObservedAt: p.clock, IngestedAt: p.clock,
		Status: scope.GenerationStatusPending, TriggerKind: scope.TriggerKindSnapshot,
		FreshnessHint: hint, SourceCommitSHA: sha, ReconcileReason: reason,
	}
}

func (p *reprojectProof) commit(generation scope.ScopeGeneration) time.Duration {
	p.t.Helper()
	stream := make(chan facts.Envelope, p.facts)
	for i := 0; i < p.facts; i++ {
		stream <- facts.Envelope{
			FactID:        fmt.Sprintf("%s-fact-%04d", generation.GenerationID, i),
			ScopeID:       generation.ScopeID,
			GenerationID:  generation.GenerationID,
			FactKind:      "file",
			StableFactKey: fmt.Sprintf("file:proof/7978:f%04d.go", i),
			ObservedAt:    generation.ObservedAt,
			Payload:       map[string]any{"relative_path": fmt.Sprintf("f%04d.go", i)},
		}
	}
	close(stream)
	start := time.Now()
	if err := p.store.CommitScopeGeneration(context.Background(), p.scope, generation, stream); err != nil {
		p.t.Fatalf("commit %s: %v", generation.GenerationID, err)
	}
	return time.Since(start)
}

func (p *reprojectProof) project() []string {
	p.t.Helper()
	ctx := context.Background()
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: p.db}, "proof-worker", time.Minute)
	var projected []string
	for range 10 {
		work, ok, err := queue.Claim(ctx)
		if err != nil {
			p.t.Fatalf("claim: %v", err)
		}
		if !ok {
			return projected
		}
		p.priorSeen = append(p.priorSeen, work.Scope.PreviousGenerationExists)
		if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
			p.t.Fatalf("ack %s: %v", work.Generation.GenerationID, err)
		}
		projected = append(projected, work.Generation.GenerationID)
	}
	p.t.Fatal("projector queue did not drain in 10 claims")
	return nil
}

func claimMaintenanceProofDSN(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN is set without ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1")
		}
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN")); dsn != "" {
		return dsn
	}
	t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN and ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1 " +
		"(or the ESHU_POSTGRES_TEST_DSN/_DISPOSABLE pair) to run the projector claim proofs")
	return ""
}

func openClaimDeadlockProofDB(t *testing.T, dsn string, conns int) *sql.DB {
	t.Helper()
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	_, pool := openDisposablePublicBootstrapCloneDB(t, claimDeadlockProofAdminDSN(t, dsn), claimDeadlockProofOptIn(t, dsn),
		"set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN and ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1 "+
			"(or the ESHU_POSTGRES_TEST_DSN/_DISPOSABLE pair) to run the projector claim proofs",
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	pool.SetMaxOpenConns(conns)
	pool.SetMaxIdleConns(conns)
	return pool
}

func openPausedClaimPool(t *testing.T, database *sql.DB, dsn string) *sql.DB {
	t.Helper()
	if _, err := database.Exec(`
CREATE FUNCTION proof_pause_on_supersede() RETURNS trigger AS $$
BEGIN
    IF NEW.status = 'superseded' AND OLD.status <> 'superseded'
       AND current_setting('eshu_proof.pause', true) = 'on' THEN
        PERFORM pg_sleep(1.5);
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER proof_pause_on_supersede BEFORE UPDATE ON fact_work_items
FOR EACH ROW EXECUTE FUNCTION proof_pause_on_supersede();
`); err != nil {
		t.Fatalf("install pause trigger: %v", err)
	}
	var searchPath string
	if err := database.QueryRow("SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read search_path: %v", err)
	}
	pausedDSN := withDSNParam(withDSNParam(withDSNParam(
		proofTargetDSN(context.Background(), t, database, dsn),
		"search_path="+strings.TrimSpace(searchPath)),
		"eshu_proof.pause=on"),
		"application_name="+pausedClaimApplicationName)
	paused, err := sql.Open("pgx", pausedDSN)
	if err != nil {
		t.Fatalf("open paused pool: %v", err)
	}
	t.Cleanup(func() { _ = paused.Close() })
	return paused
}

func proofDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	return dsn
}

type fenceGen struct {
	id, commit, status, baseline string
	isDelta, activated           bool
	minutesAgo                   int
}

var (
	genActiveA = fenceGen{id: "gen-a", commit: "A", status: "active", activated: true, minutesAgo: 60}
	genActiveB = fenceGen{id: "gen-b", commit: "B", status: "active", activated: true, minutesAgo: 30}
)

func pendingDelta(baseline string) fenceGen {
	return fenceGen{id: "gen-d", commit: "D", status: "pending", isDelta: true, baseline: baseline, minutesAgo: 5}
}

func proofTargetDSN(ctx context.Context, t *testing.T, control *sql.DB, adminDSN string) string {
	t.Helper()
	var database string
	if err := control.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	target, err := postgresproof.WithDatabase(adminDSN, database)
	if err != nil {
		t.Fatalf("retarget proof DSN at %q: %v", database, err)
	}
	return target
}

func provisionFenceProof(t *testing.T, dsn, pointer string, gens []fenceGen, claimed ...string) *sql.DB {
	t.Helper()
	database := openLivenessProofDB(t, dsn)
	pointerSQL := "NULL"
	if pointer != "" {
		pointerSQL = "'" + pointer + "'"
	}
	var seed strings.Builder
	fmt.Fprintf(&seed, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('%s', 'repository', 'github', 'proof/fence', 'git', 'proof/fence', now(), now(), 'active', %s);
`, fenceProofScope, pointerSQL)
	for _, g := range gens {
		baseline, activated := "NULL", "NULL"
		if g.baseline != "" {
			baseline = "'" + g.baseline + "'"
		}
		if g.activated {
			activated = fmt.Sprintf("now() - interval '%d minutes'", g.minutesAgo)
		}
		fmt.Fprintf(&seed, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at,
    ingested_at, status, activated_at, source_commit_sha, is_delta, delta_baseline_commit_sha)
VALUES ('%[1]s', '%[2]s', 'snapshot', now() - interval '%[3]d minutes', now() - interval '%[3]d minutes',
    '%[4]s', %[5]s, '%[6]s', %[7]t, %[8]s);
`, g.id, fenceProofScope, g.minutesAgo, g.status, activated, g.commit, g.isDelta, baseline)
	}
	for _, id := range claimed {
		fmt.Fprintf(&seed, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
    status, attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at)
VALUES ('projector_%[1]s', '%[2]s', '%[1]s', 'projector', 'source_local', 'running', 1, 'proof-worker',
    now() + interval '5 minutes', now(), '{}'::jsonb, now(), now());
`, id, fenceProofScope)
	}
	provisionLivenessSchema(t, database, seed.String())
	return database
}

func searchPathPeer(t *testing.T, dsn string, database *sql.DB) *sql.DB {
	t.Helper()
	var searchPath string
	if err := database.QueryRowContext(context.Background(), "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read search_path: %v", err)
	}
	peer := openLivenessProofDB(t, dsn)
	if _, err := peer.ExecContext(context.Background(), "SET search_path TO "+searchPath); err != nil {
		t.Fatalf("set peer search_path: %v", err)
	}
	return peer
}

func seedClaimMaintenanceScopes(t *testing.T, database *sql.DB, scopeIDs ...string) {
	t.Helper()
	for _, scopeID := range scopeIDs {
		if _, err := database.Exec(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active')
`, scopeID); err != nil {
			t.Fatalf("insert scope %s: %v", scopeID, err)
		}
	}
}

func seedClaimMaintenanceWork(
	t *testing.T,
	database *sql.DB,
	scopeID, generationID, generationStatus, workStatus string,
	age time.Duration,
	claimUntil *time.Duration,
) {
	t.Helper()
	at := time.Now().UTC().Add(-age)
	if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'push', $3, $3, $4)
`, generationID, scopeID, at, generationStatus); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
	var until any
	owner := any(nil)
	if claimUntil != nil {
		until = time.Now().UTC().Add(*claimUntil)
		owner = "other-worker"
	}
	if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7,
          '{}'::jsonb, $7, $7, $7)
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, workStatus, owner, until, at); err != nil {
		t.Fatalf("insert work %s: %v", generationID, err)
	}
}

func seedSortedLockScope(t *testing.T, database *sql.DB, scopeID, sourceSystem string) {
	t.Helper()
	if _, err := database.Exec(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES ($1, 'repository', $2, $1, $2, $1, now(), now(), 'active')
`, scopeID, sourceSystem); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
}

func waitForPausedClaimer(t *testing.T, dsn string) {
	t.Helper()
	observer, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open observer: %v", err)
	}
	defer func() { _ = observer.Close() }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var paused bool
		if err := observer.QueryRow(`
SELECT EXISTS (
    SELECT 1 FROM pg_stat_activity
    WHERE application_name = $1
      AND state = 'active'
      AND wait_event_type = 'Timeout'
      AND wait_event = 'PgSleep'
)`, pausedClaimApplicationName).Scan(&paused); err != nil {
			t.Fatalf("poll pg_stat_activity: %v", err)
		}
		if paused {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("claimer never reached pg_sleep within 10s; the racing UPDATEs would not test the recheck")
}

func withDSNParam(dsn, param string) string {
	if strings.Contains(dsn, "?") {
		return dsn + "&" + param
	}
	return dsn + "?" + param
}

const fenceProofScope = "scope-fence"

func fenceWork(generationID string) projector.ScopeGenerationWork {
	return projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: fenceProofScope},
		Generation:   scope.ScopeGeneration{GenerationID: generationID},
		WorkItemID:   "projector_" + generationID,
		AttemptCount: 1,
	}
}

func workState(t *testing.T, database *sql.DB, scopeID, generationID string) (string, string, string) {
	t.Helper()
	var status string
	var failureClass, owner sql.NullString
	if err := database.QueryRow(`
SELECT status, failure_class, lease_owner FROM fact_work_items WHERE work_item_id = $1
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID)).Scan(&status, &failureClass, &owner); err != nil {
		t.Fatalf("read work %s: %v", generationID, err)
	}
	return status, failureClass.String, owner.String
}

func durationPtr(d time.Duration) *time.Duration { return &d }

func sqlStateLabel(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return "ERR:" + err.Error()
}

func sortedCounts(prefix string, counts map[string]int) []string {
	lines := make([]string, 0, len(counts))
	for key, count := range counts {
		lines = append(lines, fmt.Sprintf("%s %s : %d", prefix, key, count))
	}
	sort.Strings(lines)
	return lines
}

func openSessionOnProofSchema(ctx context.Context, t *testing.T, control *sql.DB, dsn string) *sql.DB {
	t.Helper()
	var searchPath string
	if err := control.QueryRowContext(ctx, "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read proof search_path: %v", err)
	}
	session := openLivenessProofDB(t, proofTargetDSN(ctx, t, control, dsn))
	if _, err := session.ExecContext(ctx, "SET search_path TO "+searchPath); err != nil {
		t.Fatalf("set session search_path: %v", err)
	}
	return session
}

func proofDatabaseDeadlocks(ctx context.Context, t *testing.T, database *sql.DB) int64 {
	t.Helper()
	if _, err := database.ExecContext(ctx, "SELECT pg_stat_clear_snapshot()"); err != nil {
		t.Fatalf("clear stats snapshot: %v", err)
	}
	var deadlocks int64
	if err := database.QueryRowContext(ctx,
		"SELECT deadlocks FROM pg_stat_database WHERE datname = current_database()").Scan(&deadlocks); err != nil {
		t.Fatalf("read pg_stat_database.deadlocks: %v", err)
	}
	return deadlocks
}

func flushProofSessionStats(ctx context.Context, t *testing.T, sessions ...*sql.DB) {
	t.Helper()
	for _, session := range sessions {
		if _, err := session.ExecContext(ctx, "SELECT pg_stat_force_next_flush()"); err != nil {
			t.Fatalf("force stats flush: %v", err)
		}
		if _, err := session.ExecContext(ctx, "SELECT 1"); err != nil {
			t.Fatalf("flush stats: %v", err)
		}
	}
}

func assertWorkStatus(t *testing.T, ctx context.Context, database *sql.DB, workID, want string) {
	t.Helper()
	var got string
	if err := database.QueryRowContext(ctx, `SELECT status FROM fact_work_items WHERE work_item_id = $1`, workID).Scan(&got); err != nil {
		t.Fatalf("read work %s: %v", workID, err)
	}
	if got != want {
		t.Fatalf("work %s status = %q, want %q", workID, got, want)
	}
}

func openReprojectProof(t *testing.T) *reprojectProof {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN"))
	if baseDSN == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	ctx := context.Background()
	admin, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	// Pin pg_trgm in public before the first bootstrap: the bootstrap's own
	// CREATE EXTENSION would land in this proof's schema, and a second proof
	// opened in the same test (cell (e)) would then skip the install and fail
	// with "operator class gin_trgm_ops does not exist".
	postgresproof.InstallTrigramExtension(ctx, t, admin)
	schemaName := fmt.Sprintf("proof_7978_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		t.Fatalf("create proof schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
		_ = admin.Close()
	})
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schemaName+",public")
	parsed.RawQuery = query.Encode()
	dsn := parsed.String()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open proof schema: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("apply bootstrap: %v", err)
	}
	return &reprojectProof{
		t: t, dsn: dsn, db: database, store: pgingestion.NewIngestionStore(postgres.SQLDB{DB: database}),
		scope: scope.IngestionScope{
			ScopeID: reprojectProofScopeID, SourceSystem: "git", ScopeKind: scope.KindRepository,
			CollectorKind: scope.CollectorGit, PartitionKey: "proof/7978",
		},
		// A sub-microsecond part, as a Linux clock has: Postgres keeps
		// microseconds, so a test that compares a Go time with a stored one
		// must allow for it (CI caught one that a macOS clock hid).
		clock: time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second).Add(274071506 * time.Nanosecond),
		facts: 200, schema: schemaName,
	}
}

func claimDeadlockProofAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget claim deadlock proof DSN: %v", err)
	}
	return admin
}

func claimDeadlockProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN is set without ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	for _, family := range [][2]string{
		{"ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN", "ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE"},
		{"ESHU_REDUCER_FAIRNESS_PROOF_DSN", "ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"},
	} {
		if value := strings.TrimSpace(os.Getenv(family[0])); value != "" && dsn == value {
			return os.Getenv(family[1])
		}
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

const pausedClaimApplicationName = "eshu_7108_paused_claimer"

const upsertIngestionScopeQuery = `
WITH gate AS (
    SELECT state, retirement_id FROM repository_retirements
    WHERE repo_id = $7 AND readmitted_at IS NULL LIMIT 1
)
INSERT INTO ingestion_scopes (
    scope_id,
    scope_kind,
    source_system,
    source_key,
    parent_scope_id,
    collector_kind,
    partition_key,
    observed_at,
    ingested_at,
    status,
    active_generation_id,
    payload
)
SELECT
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb
WHERE NOT EXISTS (SELECT 1 FROM gate WHERE state <> 'complete')
ON CONFLICT (scope_id) DO UPDATE SET
    scope_kind = EXCLUDED.scope_kind,
    source_system = EXCLUDED.source_system,
    source_key = EXCLUDED.source_key,
    parent_scope_id = EXCLUDED.parent_scope_id,
    collector_kind = EXCLUDED.collector_kind,
    partition_key = EXCLUDED.partition_key,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    status = CASE
        WHEN ingestion_scopes.active_generation_id IS NOT NULL
            AND EXCLUDED.active_generation_id IS NULL
            AND EXCLUDED.status = 'pending'
        THEN ingestion_scopes.status
        ELSE EXCLUDED.status
    END,
    active_generation_id = CASE
        WHEN EXCLUDED.active_generation_id IS NOT NULL THEN EXCLUDED.active_generation_id
        ELSE ingestion_scopes.active_generation_id
    END,
    payload = EXCLUDED.payload
RETURNING (SELECT state FROM gate), (SELECT retirement_id FROM gate)
`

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

func openDisposablePublicBootstrapCloneDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	flavour string,
	timeout time.Duration,
	apply func(context.Context, *sql.DB) error,
) (context.Context, *sql.DB) {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set the family disposable opt-in to 1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, timeout, flavour, apply)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, cleanup, err := postgresproof.CloneBootstrapTemplate(ctx, dsn, optIn, template)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	t.Cleanup(cleanup)
	return ctx, db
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

const reprojectProofScopeID = "git-repository-scope:proof/7978"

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

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(postgres.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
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

func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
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
