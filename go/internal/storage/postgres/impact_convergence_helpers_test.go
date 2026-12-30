// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
)

// Test-local copies of the fanout convergence harness and recording fakes
// the root winners proofs still share after the supply fanout split.
// Keep in step with the fanout originals.

const (
	convergenceCVE      = "CVE-2026-9695"
	convergencePackage  = "pkg:npm/fanout-9695@1.0.0"
	convergenceRepo     = "repository:r_9695"
	convergenceSource   = "scope:9695:nvd"
	convergenceHolder   = "scope:9695:epss"
	convergenceOperator = "operator:vulnerability_suppressions"
)

// convergence is the harness for the end-to-end fan-out proofs: three scopes that
// each hold a copy of one CVE's finding (the NVD source scope, an EPSS scope
// whose own facts never change, and the operator suppression scope), a real
// fact loader, writer, fencing issuer and queue, and a drain loop that plays the
// reducer worker (claim, Handle, Ack) until the queue is empty.
type convergence struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	queue   postgres.ReducerQueue
	handler supplychaincore.SupplyChainImpactHandler
	fanOut  supplychaincore.SupplyChainImpactFanOut
	// handled records the scope of every Handle call, in order.
	handled []string
}

func newConvergence(t *testing.T, withOperator bool) *convergence {
	t.Helper()
	ctx, db := fanOutLiveDB(t)
	return newConvergenceOn(t, ctx, db, withOperator)
}

// newConvergenceOn is newConvergence over a database the caller opened, for proofs that
// run under another runner's env contract (#11327).
func newConvergenceOn(t *testing.T, ctx context.Context, db *sql.DB, withOperator bool) *convergence {
	t.Helper()
	c := &convergence{t: t, ctx: ctx, db: db, queue: fanOutLiveQueue(db)}
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	c.fanOut = fanOutLiveStore(db)
	c.handler = supplychaincore.SupplyChainImpactHandler{
		FactLoader:         postgres.NewFactStore(postgres.SQLDB{DB: db}),
		FencingTokenIssuer: postgres.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
		Writer: supplychaincore.PostgresSupplyChainImpactWriter{
			DB:  postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
			Now: func() time.Time { return now },
		},
		FanOut: c.fanOut,
		Now:    func() time.Time { return now },
	}
	c.seedSource()
	c.seedHolder()
	if withOperator {
		c.seedOperator()
	}
	return c
}

func (c *convergence) envelope(scope, generation, id, kind string, payload map[string]any) facts.Envelope {
	observed := time.Date(2026, 10, 31, 11, 0, 0, 0, time.UTC)
	return facts.Envelope{
		FactID: id, ScopeID: scope, GenerationID: generation, FactKind: kind, StableFactKey: id,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1, CollectorKind: "synthetic",
		SourceConfidence: facts.SourceConfidenceReported, ObservedAt: observed, Payload: payload,
		SourceRef: facts.Ref{SourceSystem: "synthetic", ScopeID: scope, GenerationID: generation, FactKey: id},
	}
}

func (c *convergence) upsert(envelopes ...facts.Envelope) {
	c.t.Helper()
	if err := postgres.NewFactStore(postgres.SQLDB{DB: c.db}).UpsertFacts(c.ctx, envelopes); err != nil {
		c.t.Fatalf("upsert facts: %v", err)
	}
}

func (c *convergence) seedSource() {
	fanOutSeedScope(c.t, c.ctx, c.db, convergenceSource, "g1")
	gen := fanOutGen(convergenceSource, "g1")
	c.upsert(
		c.envelope(convergenceSource, gen, "fact:9695:cve", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": convergenceCVE, "cve_id": convergenceCVE, "source": "nvd", "cvss_score": 7.5, "status": "Analyzed",
		}),
		c.envelope(convergenceSource, gen, "fact:9695:affected", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id": convergenceCVE, "cve_id": convergenceCVE, "package_id": convergencePackage, "ecosystem": "npm",
			"package_name": "fanout-9695", "affected_versions": []string{"1.0.0"}, "fixed_versions": []string{"1.1.0"},
		}),
		c.envelope(convergenceSource, gen, "fact:9695:consumption", factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
			"package_id": convergencePackage, "relationship_kind": "consumption", "repository_id": convergenceRepo,
			"dependency_range": "1.0.0", "canonical_writes": 1, "evidence_fact_ids": []string{"fact:9695:manifest"},
		}),
	)
	fanOutSeedItem(c.t, c.ctx, c.db, convergenceSource, "g1")
}

func (c *convergence) seedHolder() {
	fanOutSeedScope(c.t, c.ctx, c.db, convergenceHolder, "g1")
	gen := fanOutGen(convergenceHolder, "g1")
	c.upsert(c.envelope(convergenceHolder, gen, "fact:9695:epss", chain.VulnerabilityEPSSScoreFactKind, map[string]any{
		"cve_id": convergenceCVE, "probability": "0.5", "percentile": "0.9", "score_date": "2026-10-31",
	}))
	fanOutSeedItem(c.t, c.ctx, c.db, convergenceHolder, "g1")
}

// seedOperator creates an accepted_risk suppression for the advisory through the
// Postgres suppression store, which writes the operator scope's generation.
func (c *convergence) seedOperator() {
	store := postgres.NewVulnerabilitySuppressionStore(postgres.SQLDB{DB: c.db})
	authoredAt := time.Date(2026, 10, 31, 11, 30, 0, 0, time.UTC)
	result, err := store.Upsert(c.ctx, postgres.VulnerabilitySuppressionMutation{
		SuppressionID: "suppression-9695",
		ObservedAt:    authoredAt,
		Payload: map[string]any{
			"suppression_id": "suppression-9695",
			"justification":  "accepted_risk",
			"authored_at":    authoredAt.Format(time.RFC3339),
			"reason":         "compensating control",
			"evidence_ref":   "https://registry.example.com/evidence/9695",
			"scope":          map[string]any{"advisory_id": convergenceCVE},
		},
	})
	if err != nil {
		c.t.Fatalf("create suppression: %v", err)
	}
	activateAdvisorySuppressionGeneration(c.t, c.ctx, c.db, result.GenerationID)
	fanOutSeedItemAt(c.t, c.ctx, c.db, convergenceOperator, result.GenerationID)
}

// drain plays the reducer worker until the queue has nothing claimable. A
// handler error is recorded as a failed attempt, like the worker does.
func (c *convergence) drain() {
	c.t.Helper()
	for i := 0; i < 60; i++ {
		intent, ok, err := c.queue.Claim(c.ctx)
		if err != nil {
			c.t.Fatalf("claim: %v", err)
		}
		if !ok {
			return
		}
		c.handled = append(c.handled, fmt.Sprintf("%s#%d", intent.ScopeID, intent.AttemptCount))
		result, err := c.handler.Handle(c.ctx, intent)
		if err != nil {
			if failErr := c.queue.Fail(c.ctx, intent, err); failErr != nil {
				c.t.Fatalf("fail %s: %v (handle error: %v)", intent.IntentID, failErr, err)
			}
			// Retry delay is a second; make the failed item claimable now.
			if _, execErr := c.db.ExecContext(c.ctx, `UPDATE fact_work_items SET visible_at = now() - interval '1 second', next_attempt_at = NULL WHERE work_item_id = $1 AND status = 'retrying'`, intent.IntentID); execErr != nil {
				c.t.Fatalf("make retry visible: %v", execErr)
			}
			continue
		}
		if err := c.queue.Ack(c.ctx, intent, result); err != nil {
			c.t.Fatalf("ack %s: %v", intent.IntentID, err)
		}
	}
	c.t.Fatalf("queue still had work after 60 claims; handled %v", c.handled)
}

// rerun makes a scope's current item claimable again, the way a new generation or
// an operator replay would.
func (c *convergence) rerun(scope string) {
	c.t.Helper()
	if _, err := c.db.ExecContext(c.ctx, `
UPDATE fact_work_items SET status='pending', attempt_count=0, lease_owner=NULL, claim_until=NULL,
  visible_at=now(), next_attempt_at=NULL, payload = payload - 'fanout_origin'
WHERE scope_id=$1 AND domain='supply_chain_impact' AND status='succeeded'`, scope); err != nil {
		c.t.Fatalf("rerun %s: %v", scope, err)
	}
}

// rescanSource plays a collector rescan of the source scope: a new generation
// holding the same facts under new fact ids (a fact id embeds its generation), the
// CVE record's status optionally changed, activated, with a pending item. The old
// generation stays behind as superseded, like production until retention prunes it.
func (c *convergence) rescanSource(generation, status string) {
	c.t.Helper()
	gen := fanOutGen(convergenceSource, generation)
	old := fanOutGen(convergenceSource, "g1")
	if _, err := c.db.ExecContext(c.ctx, `UPDATE scope_generations SET status='superseded', superseded_at=now() WHERE generation_id = $1`, old); err != nil {
		c.t.Fatalf("supersede: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb)`, gen, convergenceSource); err != nil {
		c.t.Fatalf("insert generation: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, convergenceSource, gen); err != nil {
		c.t.Fatalf("activate: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT fact_id || ':' || $2::text, scope_id, $3, fact_kind, fact_domain_family(fact_kind), stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, false,
  CASE WHEN fact_id = 'fact:9695:cve' AND $4::text <> '' THEN jsonb_set(payload, '{status}', to_jsonb($4::text)) ELSE payload END
FROM fact_records WHERE scope_id = $1 AND generation_id = $5 AND fact_kind <> 'reducer_supply_chain_impact_finding'`,
		convergenceSource, generation, gen, status, old); err != nil {
		c.t.Fatalf("copy facts: %v", err)
	}
	fanOutSeedItemAt(c.t, c.ctx, c.db, convergenceSource, gen)
}

func (c *convergence) setSourceStatus(status string) {
	c.t.Helper()
	if _, err := c.db.ExecContext(c.ctx, `UPDATE fact_records SET payload = jsonb_set(payload, '{status}', to_jsonb($1::text)) WHERE fact_id = 'fact:9695:cve'`, status); err != nil {
		c.t.Fatalf("set status: %v", err)
	}
}

// copies returns each scope's active finding state for the CVE, read from
// the supports table the writer maintains (#10880 PR-C2). The frozen finding
// facts stay as history; the supports are the only live copy, so the
// active-generation join runs against them.
func (c *convergence) copies() map[string]string {
	c.t.Helper()
	rows, err := c.db.QueryContext(c.ctx, `
SELECT s.scope_id, s.suppression_state FROM supply_chain_impact_finding_supports s
JOIN ingestion_scopes sc ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
WHERE s.cve_id = $1`, convergenceCVE)
	if err != nil {
		c.t.Fatalf("read copies: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var scope, state string
		if err := rows.Scan(&scope, &state); err != nil {
			c.t.Fatal(err)
		}
		out[scope] = state
	}
	return out
}

// winnerState rebuilds the canonical winners and returns the surfaced state of
// the CVE's finding.

// Wiring-condition proofs for the cve_id suppression fan-out (#10019):
// the statement bound, the plan anchor, and the no-new-statement rule.
// The fixtures live in
// supply_chain_impact_fanout_suppression_cveid_live_test.go.
// recordingBeginner wraps the production beginner and records every
// statement the writer transaction runs, in order. It delegates everything,
// so the pass commits for real; it only observes. One deliberate gap: the
// wrapper does not implement the winners-capture port, so a recorded pass
// skips the dirty-log capture it would otherwise run.
type recordingBeginner struct {
	inner supplychaincore.SupplyChainImpactBeginner
	mu    sync.Mutex
	calls []recordingCall
}

type recordingTx struct {
	inner    supplychaincore.SupplyChainImpactTx
	recorder *recordingBeginner
}

func (t *recordingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	t.recorder.record(query, args)
	return t.inner.ExecContext(ctx, query, args...)
}

func (t *recordingTx) QueryContext(ctx context.Context, query string, args ...any) (supplychaincore.SupplyChainImpactRows, error) {
	t.recorder.record(query, args)
	return t.inner.QueryContext(ctx, query, args...)
}

func (t *recordingTx) Commit() error { return t.inner.Commit() }

func (t *recordingTx) Rollback() error { return t.inner.Rollback() }

const (
	fanOutLiveOperatorScope = "operator:vulnerability_suppressions"
	fanOutLiveOwner         = "fanout-worker"
)

var fanOutLiveOrigin = supplychaincore.FanOutOrigin{
	SourceScopeID: "vuln-intel://nvd/cve", SourceGenerationID: "gen-src", SourceIntentID: "intent-src",
}

func fanOutLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Route the proof through the family switch explicitly; the disposable
	// database itself resolves inside the opener.
	_ = supplyChainImpactLiveDSN(t, "#9695 holder fan-out proof")
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Second)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	db.SetMaxOpenConns(24)
	t.Cleanup(func() { _ = db.Close() })
	// The fan-out family plants its frozen finding facts in scoped
	// postgresproof.SeedFindingFacts windows at each seed site, so the proof
	// databases stay armed and the holder reads under test run armed.
	return ctx, db
}

func fanOutLiveStore(db *sql.DB) postgres.SupplyChainImpactFanOutStore {
	return postgres.SupplyChainImpactFanOutStore{
		Beginner: supportsSettledBeginner{db: db}, DB: supportsSettledDB{SQLDB: postgres.SQLDB{DB: db}, db: db}, LeaseOwner: fanOutLiveOwner,
	}
}

// settleSupportsWithBackfill runs the production backfill (RunStep) until it is
// complete and the old-writer fence is drained (#11197). The holder reads and the
// handler-entry gate answer from the supports table, and these proofs write
// finding facts directly, which no maintainer mirrors; settling makes the table
// hold exactly what a real writer would have maintained. The gate itself is not
// stubbed: it still runs its readiness predicate against the settled table.
func settleSupportsWithBackfill(ctx context.Context, db *sql.DB) error {
	if err := postgres.ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
		return fmt.Errorf("settle supports: %w", err)
	}
	return nil
}

// supportsSettledBeginner opens the holder-read transaction after settling the
// supports table.
type supportsSettledBeginner struct{ db *sql.DB }

// supportsSettledDB settles the supports table before the readiness predicate
// runs, so the handler-entry gate (which asks through the store's DB) sees a ready
// table after a proof seeded finding facts directly.
type supportsSettledDB struct {
	postgres.SQLDB
	db *sql.DB
}

func fanOutLiveQueue(db *sql.DB) postgres.ReducerQueue {
	queue := postgres.NewReducerQueue(postgres.SQLDB{DB: db}, fanOutLiveOwner, time.Minute)
	queue.RetryDelay = time.Second
	queue.MaxAttempts = 5
	queue.ClaimDomains = []reducercontract.Domain{reducercontract.DomainSupplyChainImpact}
	return queue
}

// fanOutGen is the stored generation id for a short name; generation ids are
// unique across scopes, so the scope is part of it.
func fanOutGen(scope, generation string) string { return scope + "/" + generation }

// fanOutSeedScope creates a scope whose active generation is active, plus any
// older generations as superseded.
func fanOutSeedScope(t *testing.T, ctx context.Context, db *sql.DB, scope, active string, older ...string) {
	t.Helper()
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'vulnerability_intelligence', 'synthetic', $1, 'synthetic', $1, $2, $2, 'active', '{}'::jsonb)`, scope, now); err != nil {
		t.Fatalf("seed scope %s: %v", scope, err)
	}
	for _, short := range older {
		id := fanOutGen(scope, short)
		if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'superseded', $3, '{}'::jsonb)`, id, scope, now); err != nil {
			t.Fatalf("seed generation %s: %v", id, err)
		}
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', $3, $3, 'active', $3, '{}'::jsonb)`, fanOutGen(scope, active), scope, now); err != nil {
		t.Fatalf("seed active generation %s: %v", active, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, fanOutGen(scope, active)); err != nil {
		t.Fatalf("activate %s: %v", active, err)
	}
}

// fanOutItemID mirrors the queue's stable work-item identity (#11215:
// scope, generation, domain, entity key with ":" and "/" replaced by "_",
// plus "_" and the first 16 hex chars of SHA-256 over the length-prefixed
// raw tuple), so a seeded item and the one the enqueue path would create
// collide the way a real one does.
func fanOutItemID(scope, generation string) string {
	parts := []string{scope, generation, "supply_chain_impact", "supply_chain_impact:" + scope}
	clean := func(part string) string {
		return strings.NewReplacer(":", "_", "/", "_").Replace(strings.TrimSpace(part))
	}
	readable := make([]string, 0, len(parts))
	hash := sha256.New()
	var frame [8]byte
	for _, part := range parts {
		if strings.TrimSpace(part) != "" {
			readable = append(readable, clean(part))
		}
		binary.BigEndian.PutUint64(frame[:], uint64(len(part)))
		_, _ = hash.Write(frame[:])
		_, _ = hash.Write([]byte(part))
	}
	return "reducer_" + strings.Join(readable, "_") + "_" + hex.EncodeToString(hash.Sum(nil))[:16]
}

// fanOutSeedItem inserts a pending supply_chain_impact item and returns its id.
func fanOutSeedItem(t *testing.T, ctx context.Context, db *sql.DB, scope, generation string) string {
	t.Helper()
	return fanOutSeedItemAt(t, ctx, db, scope, fanOutGen(scope, generation))
}

// fanOutSeedItemAt inserts a pending item at an exact stored generation id.
func fanOutSeedItemAt(t *testing.T, ctx context.Context, db *sql.DB, scope, generation string) string {
	t.Helper()
	id := fanOutItemID(scope, generation)
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
  status, attempt_count, payload, created_at, updated_at)
VALUES ($1, $2, $3, 'reducer', 'supply_chain_impact', 'scope', $2, 'pending', 0,
  jsonb_build_object('entity_key', $1::text, 'reason', 'fanout proof', 'fact_id', $1::text, 'source_system', 'vuln'),
  now() - interval '1 minute', now() - interval '1 minute')`, id, scope, generation); err != nil {
		t.Fatalf("seed item %s: %v", id, err)
	}
	return id
}

func seedScopeAndGen11943(t *testing.T, ctx context.Context, db *sql.DB, scopeID, genID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload) VALUES ($1, 'synthetic', 'synthetic', $1, 'synthetic', $1, NOW(), NOW(), 'active', $2, '{}'::jsonb) ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = EXCLUDED.active_generation_id, status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload) VALUES ($2, $1, 'synthetic', NOW(), NOW(), 'active', NOW(), '{}'::jsonb) ON CONFLICT (generation_id) DO UPDATE SET status = 'active'`, scopeID, genID); err != nil {
		t.Fatalf("seed gen %s: %v", genID, err)
	}
}

// Begin settles the supports, then opens the transaction.
func (b supportsSettledBeginner) Begin(ctx context.Context) (db.Transaction, error) {
	if err := settleSupportsWithBackfill(ctx, b.db); err != nil {
		return nil, err
	}
	return postgres.SQLDB{DB: b.db}.Begin(ctx)
}

type recordingCall struct {
	query string
	args  []any
}

func (b *recordingBeginner) BeginSupplyChainImpactTx(ctx context.Context) (supplychaincore.SupplyChainImpactTx, error) {
	tx, err := b.inner.BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return nil, err
	}
	return &recordingTx{inner: tx, recorder: b}, nil
}

func (b *recordingBeginner) record(query string, args []any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, recordingCall{query: query, args: args})
}

func fanOutLiveFinding(cve string) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID: cve, PackageID: "pkg:npm/" + strings.ToLower(cve), Ecosystem: "npm", ObservedVersion: "1.0.0",
		Status: supplychaincore.SupplyChainImpactAffectedExact, RepositoryID: "repository:r_9695",
	}
}

const (
	writeStopKind      = "reducer_supply_chain_impact_finding"
	writeStopOtherKind = "reducer_container_image_identity"
	writeStopMigration = "358_supply_chain_impact_finding_fact_write_stop.sql"

	writeStopInsert = `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, source_system, source_fact_key,
    observed_at, ingested_at, is_tombstone, payload, fencing_token)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, 'synthetic', $1, now(), now(), FALSE, '{"cve_id":"CVE-2026-0001"}'::jsonb, 1)`
	writeStopUpsert = writeStopInsert + `
ON CONFLICT (domain_family, fact_id) DO UPDATE SET payload = EXCLUDED.payload`
)

func writeStopTriggerState(t *testing.T, ctx context.Context, db *sql.DB) string {
	t.Helper()
	var state string
	if err := db.QueryRowContext(ctx, `
SELECT tgenabled::text FROM pg_trigger
WHERE tgrelid = 'fact_records'::regclass AND tgname = $1 AND NOT tgisinternal`,
		postgresproof.FindingWriteStopTrigger).Scan(&state); err != nil {
		t.Fatalf("read the write stop trigger state: %v", err)
	}
	return state
}

func writeStopFactCount(t *testing.T, ctx context.Context, db *sql.DB, kind string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM fact_records WHERE fact_kind = $1`, kind).Scan(&n); err != nil {
		t.Fatalf("count %s facts: %v", kind, err)
	}
	return n
}

// requireWriteStop asserts err is the stop's real error: the *pgconn.PgError carries
// SQLSTATE 55000, the constraint name and the table, and the reducer's transaction
// classifies it as the retryable, non-counting supply_chain_impact_fact_write_stopped.
func requireWriteStop(t *testing.T, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error = %v (%T), want a *pgconn.PgError from the trigger", err, err)
	}
	if pgErr.Code != "55000" || pgErr.ConstraintName != "fact_records_reject_supply_chain_impact_finding" || pgErr.TableName != "fact_records" {
		t.Fatalf("PgError code=%q constraint=%q table=%q, want 55000, fact_records_reject_supply_chain_impact_finding, fact_records: the C0 classifier fires only on that pair",
			pgErr.Code, pgErr.ConstraintName, pgErr.TableName)
	}
	if !strings.Contains(pgErr.Message, "supply_chain_impact_finding_supports") {
		t.Fatalf("message %q does not name the supports table", pgErr.Message)
	}
}

// queryScopes runs a two-argument (ids, ownScope) holder query and returns
// the ordered scope ids.
func queryScopes(t *testing.T, ctx context.Context, querier holderQueryRunner, query string, ids []string, ownScope string) []string {
	t.Helper()
	rows, err := querier.QueryContext(ctx, query, ids, ownScope)
	if err != nil {
		t.Fatalf("holder query %v: %v", ids, err)
	}
	var out []string
	for rows.Next() {
		var scope string
		if err := rows.Scan(&scope); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		out = append(out, scope)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("read holder rows: %v", err)
	}
	return out
}

// gatedPass runs a claimed holder pass in the background and parks it after its
// evidence load, before its writer commits: the window the in-flight read exists
// for. release lets it finish and acknowledges it.
type gatedPass struct {
	c      *convergence
	intent reducercontract.Intent
	gate   *raceGateWriter
	done   chan error
}

// raceRetryableErr is any transient, counting, retryable pass failure.
type raceRetryableErr struct{}

func open11943FullBootstrapLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := supplyChainImpactLiveDSN(t, "#11943 Stage 2A full-bootstrap live proof")
	db := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		if err := postgres.ApplyBootstrapWithoutContentSearchIndexes(ctx, postgres.SQLDB{DB: database}); err != nil {
			return err
		}
		_, err := database.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_associations (finding_fact_id TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS scanner_image_result_fact_classifications (finding_fact_id TEXT PRIMARY KEY, source_class TEXT NOT NULL, lifecycle TEXT NOT NULL);`)
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	return ctx, db
}

// fallbackFinding builds a minimal valid finding for the convergence proof.
func fallbackFinding(cve, pkg string) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID:           cve,
		PackageID:       pkg,
		Ecosystem:       "npm",
		ObservedVersion: "1.0.0",
		Status:          supplychaincore.SupplyChainImpactAffectedExact,
	}
}

func (raceRetryableErr) Error() string { return "injected transient failure" }

// holderQueryRunner is the QueryContext surface shared by *sql.DB and
// *sql.Tx.
type holderQueryRunner interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func fanOutItem(t *testing.T, ctx context.Context, db *sql.DB, id string) fanOutItemState {
	t.Helper()
	var (
		state    fanOutItemState
		reopened sql.NullTime
		origin   sql.NullString
	)
	if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required, attempt_count, reopened_at, payload->'fanout_origin'->>'scope_id'
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&state.status, &state.flag, &state.attempts, &reopened, &origin); err != nil {
		t.Fatalf("read item %s: %v", id, err)
	}
	state.reopened, state.originSrc = reopened.Valid, origin.String
	return state
}

const (
	rekeyCommitter = "scope:10408:committer"
	rekeyHolder    = "scope:10408:holder"
	rekeyCVE       = "CVE-2026-0401"
	rekeyMember    = "GHSA-0401-bbbb"
	rekeyPrivate   = "GHSA-0401-aaaa"
	rekeyPackageA  = "pkg:npm/rekey-10408-a@1.0.0"
	rekeyPackageB  = "pkg:npm/rekey-10408-b@1.0.0"
)

// rekeyProof is the live harness for the #10408 re-key fan-out proofs: two
// scopes whose findings share alias-group members (or diverge on private
// member ids), a real fact loader, writer, fencing issuer and queue, and a
// drain loop that plays the reducer worker (claim, Handle, Ack) until the
// queue is empty.
type rekeyProof struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	queue   postgres.ReducerQueue
	handler supplychaincore.SupplyChainImpactHandler
	fanOut  supplychaincore.SupplyChainImpactFanOut
	handled []string
	// holderBudget, when positive, routes the holder scope's passes through
	// a handler with that evidence budget. holderHandler caches it.
	holderBudget  int
	holderHandler *supplychaincore.SupplyChainImpactHandler
}

func newRekeyProof(t *testing.T) *rekeyProof {
	t.Helper()
	ctx, db := fanOutLiveDB(t)
	now := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	fanOut := fanOutLiveStore(db)
	return &rekeyProof{
		t: t, ctx: ctx, db: db, queue: fanOutLiveQueue(db), fanOut: fanOut,
		handler: supplychaincore.SupplyChainImpactHandler{
			FactLoader:         postgres.NewFactStore(postgres.SQLDB{DB: db}),
			FencingTokenIssuer: postgres.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
			Writer:             supplychaincore.PostgresSupplyChainImpactWriter{DB: postgres.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}}, Now: func() time.Time { return now }},
			FanOut:             fanOut,
			Now:                func() time.Time { return now },
		},
	}
}

func (c *convergence) startGatedPass(intent reducercontract.Intent) *gatedPass {
	c.t.Helper()
	gate := &raceGateWriter{inner: c.handler.Writer, loaded: make(chan struct{}), release: make(chan struct{})}
	handler := c.handler
	handler.Writer = gate
	pass := &gatedPass{c: c, intent: intent, gate: gate, done: make(chan error, 1)}
	go func() {
		result, err := handler.Handle(c.ctx, intent)
		if err != nil {
			pass.done <- err
			return
		}
		pass.done <- c.queue.Ack(c.ctx, intent, result)
	}()
	<-gate.loaded
	return pass
}

func (p *gatedPass) finish() {
	p.c.t.Helper()
	close(p.gate.release)
	if err := <-p.done; err != nil {
		p.c.t.Fatalf("gated pass: %v", err)
	}
}

func (c *convergence) raceClaim(wantScope string) reducercontract.Intent {
	c.t.Helper()
	intent, ok, err := c.queue.Claim(c.ctx)
	if err != nil || !ok {
		c.t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if wantScope != "" && intent.ScopeID != wantScope {
		c.t.Fatalf("claimed %s, want %s", intent.ScopeID, wantScope)
	}
	return intent
}

type raceGateWriter struct {
	inner   supplychaincore.SupplyChainImpactWriter
	loaded  chan struct{}
	release chan struct{}
	once    sync.Once
}

type fanOutItemState struct {
	status    string
	flag      bool
	attempts  int
	reopened  bool
	originSrc string
}

func (c *rekeyProof) envelope(scope, generation, id, kind string, payload map[string]any) facts.Envelope {
	c.t.Helper()
	observed := time.Date(2026, 10, 31, 11, 0, 0, 0, time.UTC)
	return facts.Envelope{
		FactID: id, ScopeID: scope, GenerationID: fanOutGen(scope, generation), FactKind: kind, StableFactKey: id,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1, CollectorKind: "synthetic",
		SourceConfidence: facts.SourceConfidenceReported, ObservedAt: observed, Payload: payload,
		SourceRef: facts.Ref{SourceSystem: "synthetic", ScopeID: scope, GenerationID: fanOutGen(scope, generation), FactKey: id},
	}
}

func (c *rekeyProof) upsert(envelopes ...facts.Envelope) {
	c.t.Helper()
	if err := postgres.NewFactStore(postgres.SQLDB{DB: c.db}).UpsertFacts(c.ctx, envelopes); err != nil {
		c.t.Fatalf("upsert facts: %v", err)
	}
}

func (c *rekeyProof) consumption(scope, generation, id, pkg, repo string) facts.Envelope {
	return c.envelope(scope, generation, id, factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
		"package_id": pkg, "relationship_kind": "consumption", "repository_id": repo,
		"dependency_range": "1.0.0", "canonical_writes": 1, "evidence_fact_ids": []string{id + ":manifest"},
	})
}

func (c *rekeyProof) affectedPackage(scope, generation, id, advisory, pkg string) facts.Envelope {
	return c.envelope(scope, generation, id, chain.VulnerabilityAffectedPackageFactKind, map[string]any{
		"advisory_id": advisory, "package_id": pkg, "ecosystem": "npm",
		"package_name": "rekey-10408", "affected_versions": []string{"1.0.0"}, "fixed_versions": []string{"1.1.0"},
	})
}

func (c *rekeyProof) drain() {
	c.t.Helper()
	for i := 0; i < 60; i++ {
		intent, ok, err := c.queue.Claim(c.ctx)
		if err != nil {
			c.t.Fatalf("claim: %v", err)
		}
		if !ok {
			return
		}
		c.handled = append(c.handled, intent.ScopeID)
		result, err := c.handlerFor(intent.ScopeID).Handle(c.ctx, intent)
		if err != nil {
			if failErr := c.queue.Fail(c.ctx, intent, err); failErr != nil {
				c.t.Fatalf("fail %s: %v (handle error: %v)", intent.IntentID, failErr, err)
			}
			if _, execErr := c.db.ExecContext(c.ctx, `UPDATE fact_work_items SET visible_at = now() - interval '1 second', next_attempt_at = NULL WHERE work_item_id = $1 AND status = 'retrying'`, intent.IntentID); execErr != nil {
				c.t.Fatalf("make retry visible: %v", execErr)
			}
			continue
		}
		if err := c.queue.Ack(c.ctx, intent, result); err != nil {
			c.t.Fatalf("ack %s: %v", intent.IntentID, err)
		}
	}
	c.t.Fatalf("queue still had work after 60 claims; handled %v", c.handled)
}

func (c *rekeyProof) claim(wantScope string) reducercontract.Intent {
	c.t.Helper()
	intent, ok, err := c.queue.Claim(c.ctx)
	if err != nil || !ok {
		c.t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if wantScope != "" && intent.ScopeID != wantScope {
		c.t.Fatalf("claimed %s, want %s", intent.ScopeID, wantScope)
	}
	return intent
}

func (c *rekeyProof) rerun(scope string) {
	c.t.Helper()
	if _, err := c.db.ExecContext(c.ctx, `
UPDATE fact_work_items SET status='pending', attempt_count=0, lease_owner=NULL, claim_until=NULL,
  visible_at=now(), next_attempt_at=NULL, payload = payload - 'fanout_origin'
WHERE scope_id=$1 AND domain='supply_chain_impact' AND status='succeeded'`, scope); err != nil {
		c.t.Fatalf("rerun %s: %v", scope, err)
	}
}

// findingKeys returns every scope's active finding rows as scope/cve/advisory
// triples for diagnosis and convergence assertions, read from the supports
// table the writer maintains (#10880 PR-C2). The payload stays verbatim in
// the support, so the member-set arm reads it there.
func (c *rekeyProof) findingKeys() []string {
	c.t.Helper()
	rows, err := c.db.QueryContext(c.ctx, `
SELECT s.scope_id, s.cve_id, s.advisory_id,
       COALESCE(s.payload #>> '{provenance,advisory_group_members}', '')
FROM supply_chain_impact_finding_supports s
JOIN ingestion_scopes sc ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
ORDER BY 1, 2, 3`)
	if err != nil {
		c.t.Fatalf("read finding keys: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var scope, cve, advisory, members string
		if err := rows.Scan(&scope, &cve, &advisory, &members); err != nil {
			c.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s cve=%s advisory=%s members=%s", scope, cve, advisory, members))
	}
	if err := rows.Err(); err != nil {
		c.t.Fatalf("iterate finding keys: %v", err)
	}
	return out
}

// keysByScope returns the sorted cve_id keys of one scope's active findings,
// read from the supports table (#10880 PR-C2).
func (c *rekeyProof) keysByScope(scope string) []string {
	c.t.Helper()
	rows, err := c.db.QueryContext(c.ctx, `
SELECT DISTINCT s.cve_id FROM supply_chain_impact_finding_supports s
JOIN ingestion_scopes sc ON sc.scope_id = s.scope_id AND sc.active_generation_id = s.generation_id
WHERE s.scope_id = $1 ORDER BY 1`, scope)
	if err != nil {
		c.t.Fatalf("read scope keys: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			c.t.Fatal(err)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatalf("iterate scope keys: %v", err)
	}
	sort.Strings(out)
	return out
}

func (c *rekeyProof) handledCount(scope string) int {
	n := 0
	for _, s := range c.handled {
		if s == scope {
			n++
		}
	}
	return n
}

// copyGeneration copies one scope's non-finding facts to a new active
// generation, the way a collector rescan would, and seeds its queue item.
func (c *rekeyProof) copyGeneration(scope, from, to string) {
	c.t.Helper()
	old := fanOutGen(scope, from)
	if _, err := c.db.ExecContext(c.ctx, `UPDATE scope_generations SET status='superseded', superseded_at=now() WHERE generation_id = $1`, old); err != nil {
		c.t.Fatalf("supersede: %v", err)
	}
	gen := fanOutGen(scope, to)
	if _, err := c.db.ExecContext(c.ctx, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1, $2, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb)`, gen, scope); err != nil {
		c.t.Fatalf("insert generation: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, gen); err != nil {
		c.t.Fatalf("activate: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT fact_id || ':' || $2::text, scope_id, $3, fact_kind, fact_domain_family(fact_kind), stable_fact_key, schema_version, collector_kind,
  source_confidence, source_system, source_fact_key, observed_at, ingested_at, false, payload
FROM fact_records WHERE scope_id = $1 AND generation_id = $4 AND fact_kind <> 'reducer_supply_chain_impact_finding'`,
		scope, to, gen, old); err != nil {
		c.t.Fatalf("copy facts: %v", err)
	}
	fanOutSeedItemAt(c.t, c.ctx, c.db, scope, gen)
}

// seedLateAliasPair seeds the criterion-9 late-alias world: the committer
// holds a lone CVE finding, and the holder holds a GHSA-only advisory group
// (no CVE anywhere) keyed by a private advisory id the committer never sees.
// The packages differ per scope so neither scope's closure absorbs the other.

const (
	rekeySurvivor = rekeyCVE
	rekeyDead     = "CVE-2026-0402"
)

// seedNoRowHolder creates a scope that holds no finding row and one EPSS fact
// for the CVE, with no work item: the row read cannot see it, so only the
// in-flight arm can flag it.
func (c *convergence) seedNoRowHolder(scope string) {
	c.t.Helper()
	fanOutSeedScope(c.t, c.ctx, c.db, scope, "g1")
	c.upsert(c.envelope(scope, fanOutGen(scope, "g1"), "fact:10972:epss:"+scope, "vulnerability.epss_score", map[string]any{
		"cve_id": convergenceCVE, "probability": "0.5", "percentile": "0.9", "score_date": "2026-10-31",
	}))
}

// claimTarget claims until scope's item is claimed. Any other item claimed
// first is a pass this test's own passes reopened (a holder's fan-out reopens
// the scopes holding its CVE, scope:9695:epss among them); it runs to its
// acknowledgement so it is not left in flight.
func (c *convergence) claimTarget(scope string) reducercontract.Intent {
	c.t.Helper()
	for i := 0; i < 10; i++ {
		intent := c.raceClaim("")
		if intent.ScopeID == scope {
			return intent
		}
		c.finishClaimed(intent)
	}
	c.t.Fatalf("scope %s was not claimable within 10 claims", scope)
	return reducercontract.Intent{}
}

// holderBudget, when positive, routes the holder scope's passes through a
// handler with that evidence budget, so the holder truncates while the
// committer loads fully.
func (c *rekeyProof) handlerFor(scope string) supplychaincore.SupplyChainImpactHandler {
	if c.holderBudget > 0 && scope == rekeyHolder {
		if c.holderHandler == nil {
			holder := c.handler
			holder.EvidenceBudget = c.holderBudget
			c.holderHandler = &holder
		}
		return *c.holderHandler
	}
	return c.handler
}

// rescanAddEdge copies the committer to a second generation with an alias edge
// from the dead id to the survivor, modelling the merge.
func (c *rekeyProof) rescanAddEdge() {
	c.t.Helper()
	c.copyGeneration(rekeyCommitter, "g1", "g2")
	aliases, err := json.Marshal([]string{rekeySurvivor})
	if err != nil {
		c.t.Fatalf("marshal aliases: %v", err)
	}
	if _, err := c.db.ExecContext(c.ctx, `
UPDATE fact_records SET payload = jsonb_set(payload, '{aliases}', $3::jsonb)
WHERE scope_id = $1 AND generation_id = $2 AND fact_id = 'fact:10408:dead:g2'`, rekeyCommitter, fanOutGen(rekeyCommitter, "g2"), string(aliases)); err != nil {
		c.t.Fatalf("add edge: %v", err)
	}
}

func (g *raceGateWriter) WriteSupplyChainImpactFindings(ctx context.Context, w supplychaincore.SupplyChainImpactWrite) (supplychaincore.SupplyChainImpactWriteResult, error) {
	g.once.Do(func() { close(g.loaded); <-g.release })
	return g.inner.WriteSupplyChainImpactFindings(ctx, w)
}

func fanOutStoredPayload(t *testing.T, db *sql.DB, id string) map[string]any {
	t.Helper()
	var raw []byte
	if err := db.QueryRow(`SELECT payload FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&raw); err != nil {
		t.Fatalf("read payload %s: %v", id, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode payload %s: %v", id, err)
	}
	return payload
}

// reopenOutcome reopens one holder through the fan-out port and returns only
// its outcome, for the race proofs that assert the outcome alone.
func reopenOutcome(ctx context.Context, port supplychaincore.SupplyChainImpactFanOut, holder string, origin supplychaincore.FanOutOrigin) (supplychaincore.FanOutOutcome, error) {
	reopen, err := port.ReopenHolderDetailed(ctx, holder, origin)
	return reopen.Outcome, err
}

// seedRekeyOperator creates an accepted_risk suppression scoped to the given
// advisory through the durable suppression store and seeds the operator item.

// suppressionStates returns each active finding key of one scope mapped to
// its persisted suppression_state, for the carry assertions, read from the
// supports table (#10880 PR-C2).

// seedCarrySuppression creates an operator suppression with the given id,
// scope anchor JSON, and timestamps through the durable suppression store. An
// empty expiresAt means timeless. It does not activate or seed the operator
// item: successive mutations accumulate into newer generations, so the caller
// finalizes once with activateCarryOperator.

// finishClaimed runs a claimed pass to its acknowledgement.
func (c *convergence) finishClaimed(intent reducercontract.Intent) {
	c.t.Helper()
	result, err := c.handler.Handle(c.ctx, intent)
	if err != nil {
		c.t.Fatalf("pass %s: %v", intent.ScopeID, err)
	}
	if err := c.queue.Ack(c.ctx, intent, result); err != nil {
		c.t.Fatalf("ack %s: %v", intent.ScopeID, err)
	}
}

// seedScopedFindingRow writes one active finding row with package identity
// for the seed-read proof.
func seedScopedFindingRow(t *testing.T, ctx context.Context, db *sql.DB, scope, generation, factID, cve, advisory, pkg, purl, name, eco string, tombstone bool) {
	t.Helper()
	// The plant is frozen finding history, so it runs in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and the seed read under test runs armed.
	postgresproof.SeedFindingFacts(t, db, func() {
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', 'synthetic', $1, now(), now(), $5,
  jsonb_build_object('cve_id', $6::text, 'advisory_id', $7::text, 'package_id', $8::text, 'purl', $9::text,
    'package_name', $10::text, 'ecosystem', $11::text))`,
			factID, scope, fanOutGen(scope, generation), facts.ReducerSupplyChainImpactFindingFactKind,
			tombstone, cve, advisory, pkg, purl, name, eco); err != nil {
			t.Fatalf("seed finding row %s: %v", factID, err)
		}
	})
	// The seed read answers from the supports table (#11197), which no
	// maintainer filled for a directly written fact.
	settleSupplyChainImpactSupports(t, ctx, db)
}
