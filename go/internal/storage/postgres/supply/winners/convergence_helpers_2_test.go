// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
)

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

type gatedPass struct {
	c      *convergence
	intent reducercontract.Intent
	gate   *raceGateWriter
	done   chan error
}

// raceRetryableErr is any transient, counting, retryable pass failure.
type raceRetryableErr struct{}

func fallbackFinding(cve, pkg string) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID:           cve,
		PackageID:       pkg,
		Ecosystem:       "npm",
		ObservedVersion: "1.0.0",
		Status:          supplychaincore.SupplyChainImpactAffectedExact,
	}
}

// Retryable and FailureClass make the queue classify the failure as a
// counting retry (retrying, not dead_letter), matching the fanout copy.
func (raceRetryableErr) Error() string        { return "injected transient failure" }
func (raceRetryableErr) Retryable() bool      { return true }
func (raceRetryableErr) FailureClass() string { return "fanout_race_injected_transient" }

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

const (
	goFenceAdvisory   = "GO-2026-10055"
	goFenceModule     = "example.com/fence"
	goFencePackage    = "gomod://proxy.golang.org/example.com/fence"
	goFenceRepository = "repository:r_0001a055"
	goFenceHolder     = "scope:10055:osv"
	goFenceScope      = "go-reachability://" + goFenceRepository
)

func seedGoFenceChain(c *convergence) (holderItem, generationID string) {
	c.t.Helper()
	fanOutSeedScope(c.t, c.ctx, c.db, goFenceHolder, "g1")
	holderGeneration := fanOutGen(goFenceHolder, "g1")
	c.upsert(
		c.envelope(goFenceHolder, holderGeneration, "fact:10055:cve", chain.VulnerabilityCVEFactKind, map[string]any{
			"advisory_id": goFenceAdvisory, "cve_id": goFenceAdvisory, "source": "osv", "cvss_score": 7.5,
			"aliases": []any{goFenceAdvisory},
		}),
		c.envelope(goFenceHolder, holderGeneration, "fact:10055:affected", chain.VulnerabilityAffectedPackageFactKind, map[string]any{
			"advisory_id": goFenceAdvisory, "cve_id": goFenceAdvisory, "package_id": goFencePackage, "ecosystem": "gomod",
			"package_name": goFenceModule, "purl": "pkg:golang/" + goFenceModule, "fixed_versions": []any{"1.2.0"},
			"affected_ranges": []any{map[string]any{"type": "SEMVER", "events": []any{
				map[string]any{"introduced": "0"}, map[string]any{"fixed": "1.2.0"},
			}}},
		}),
		c.envelope(goFenceHolder, holderGeneration, "fact:10055:consumption", factschema.FactKindReducerPackageConsumptionCorrelation, map[string]any{
			"package_id": goFencePackage, "relationship_kind": "consumption", "repository_id": goFenceRepository,
			"dependency_range": "v1.1.0", "canonical_writes": 1, "evidence_fact_ids": []string{"fact:10055:manifest"},
		}),
	)
	holderItem = fanOutSeedItem(c.t, c.ctx, c.db, goFenceHolder, "g1")

	fanOutSeedScope(c.t, c.ctx, c.db, goFenceScope, "g1")
	generationID = fanOutGen(goFenceScope, "g1")
	c.upsert(
		c.envelope(goFenceScope, generationID, "fact:10055:module", chain.VulnerabilityGoModuleEvidenceFactKind, map[string]any{
			"repository_id": goFenceRepository, "relative_path": "go.mod", "module_path": goFenceModule,
			"required_version": "v1.1.0", "indirect": false, "replacement_path": "", "replacement_version": "",
			"ecosystem": "go-module", "package_id": "go-module/proxy.golang.org/" + goFenceModule,
			"package_name": goFenceModule, "line_number": 5,
		}),
		c.envelope(goFenceScope, generationID, "fact:10055:reach", chain.VulnerabilityGoCallReachabilityFactKind, map[string]any{
			"repository_id": goFenceRepository, "osv_id": goFenceAdvisory, "deepest_module": goFenceModule,
			"deepest_package": "", "deepest_symbol": "", "reachability_level": "not_called",
			"trace": []map[string]string{{"module": goFenceModule, "version": "v1.1.0"}},
		}),
	)
	return holderItem, generationID
}

func assertGoFenceWinnerVerdict(c *convergence, cveID, wantRuntime, wantState string) {
	c.t.Helper()
	rows := goFenceWinnersForCVE(c, cveID)
	if got := goFenceWinnersTableCount(c, cveID); got != len(rows) {
		c.t.Fatalf("API rows for %s = %d, want the %d canonical winners rows (one winners row per canonical key)", cveID, len(rows), got)
	}
	if len(rows) == 0 {
		c.t.Fatalf("no winners rows for %s", cveID)
	}
	for _, row := range rows {
		if row.RuntimeReachability != wantRuntime {
			c.t.Fatalf("winner %s runtime reachability = %q, want %q (rows %+v)", row.FindingID, row.RuntimeReachability, wantRuntime, rows)
		}
		if row.Reachability == nil || row.Reachability.State != wantState || row.Reachability.Source != "govulncheck" {
			c.t.Fatalf("winner %s reachability block = %+v, want state %q source govulncheck", row.FindingID, row.Reachability, wantState)
		}
	}
}

func goFenceWinnersForCVE(c *convergence, cveID string) []goFenceWinnerRow {
	c.t.Helper()
	if err := (supplywinners.SupplyChainImpactWinnersStore{DB: postgres.SQLDB{DB: c.db}}).RebuildAllWinners(c.ctx); err != nil {
		c.t.Fatalf("rebuild winners: %v", err)
	}
	rows, err := c.db.QueryContext(c.ctx, `
SELECT finding_id, payload
FROM supply_chain_impact_canonical_winners
WHERE cve_id = $1`, cveID)
	if err != nil {
		c.t.Fatalf("query winners: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []goFenceWinnerRow
	for rows.Next() {
		var (
			findingID string
			payload   []byte
		)
		if err := rows.Scan(&findingID, &payload); err != nil {
			c.t.Fatalf("scan winner: %v", err)
		}
		var row goFenceWinnerRow
		if err := json.Unmarshal(payload, &row); err != nil {
			c.t.Fatalf("unmarshal winner payload: %v", err)
		}
		if row.FindingID == "" {
			row.FindingID = findingID
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		c.t.Fatalf("iterate winners: %v", err)
	}
	return out
}

type goFenceWinnerRow struct {
	FindingID           string                     `json:"finding_id"`
	RuntimeReachability string                     `json:"runtime_reachability"`
	Reachability        *goFenceWinnerReachability `json:"reachability"`
}

type goFenceWinnerReachability struct {
	State  string `json:"state"`
	Source string `json:"source"`
}

func goFenceWinnersTableCount(c *convergence, cveID string) int {
	c.t.Helper()
	var count int
	if err := c.db.QueryRowContext(c.ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners WHERE cve_id = $1`, cveID).Scan(&count); err != nil {
		c.t.Fatalf("count winners rows for %s: %v", cveID, err)
	}
	return count
}
