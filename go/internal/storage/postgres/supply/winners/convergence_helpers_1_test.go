// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
	supplysuppression "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/suppression"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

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
	queue   reducerqueue.ReducerQueue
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
		FactLoader:         factstore.NewFactStore(postgres.SQLDB{DB: db}),
		FencingTokenIssuer: supplywinners.PostgresSupplyChainImpactFencingTokenIssuer{DB: postgres.SQLDB{DB: db}},
		Writer: supplychaincore.PostgresSupplyChainImpactWriter{
			DB:  supplywinners.SupplyChainImpactBeginner{Beginner: postgres.SQLDB{DB: db}},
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
	if err := factstore.NewFactStore(postgres.SQLDB{DB: c.db}).UpsertFacts(c.ctx, envelopes); err != nil {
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
	store := supplysuppression.NewVulnerabilitySuppressionStore(postgres.SQLDB{DB: c.db})
	authoredAt := time.Date(2026, 10, 31, 11, 30, 0, 0, time.UTC)
	result, err := store.Upsert(c.ctx, supplysuppression.VulnerabilitySuppressionMutation{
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

func fanOutLiveStore(db *sql.DB) supplyfanout.SupplyChainImpactFanOutStore {
	return supplyfanout.SupplyChainImpactFanOutStore{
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
	if err := ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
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

func fanOutLiveQueue(db *sql.DB) reducerqueue.ReducerQueue {
	queue := reducerqueue.NewReducerQueue(postgres.SQLDB{DB: db}, fanOutLiveOwner, time.Minute)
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

func settleSupplyChainImpactSupports(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	if err := ProofSyncSupportsFromFacts(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("sync supports from seeded facts: %v", err)
	}
}

func activateAdvisorySuppressionGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
UPDATE scope_generations
SET status = 'active', activated_at = NOW()
WHERE generation_id = $1
  AND scope_id = 'operator:vulnerability_suppressions'`,
		generationID,
	); err != nil {
		t.Fatalf("activate suppression generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
UPDATE ingestion_scopes
SET active_generation_id = $1, status = 'active'
WHERE scope_id = 'operator:vulnerability_suppressions'`,
		generationID,
	); err != nil {
		t.Fatalf("activate suppression scope: %v", err)
	}
}
