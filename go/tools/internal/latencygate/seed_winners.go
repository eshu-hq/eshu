// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package latencygate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	pgstore "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// WinnersSourcesPerGroup is the number of source facts seeded per canonical
// key: every group rebuilds to one winner with source_count > 1, so the
// legacy read-time dedup the winners leg replaces has real work to do.
const WinnersSourcesPerGroup = 5

// winnersSeedFactKind is the reducer-derived fact kind backing the impact
// finding read model. It must stay identical to the query read model's
// FindingFactKind: the rebuild's active_facts CTE filters on this literal,
// so a drift would seed facts the rebuild never sees and the winners leg
// would measure an empty table while claiming a populated one.
// TestWinnersSeedFactKindMatchesReadModel pins the string.
const winnersSeedFactKind = "reducer_supply_chain_impact_finding"

// WinnersFactAnchor is one scope generation that carries finding facts. The
// seed anchors on the plan's active generations only: the rebuild's
// active_facts CTE joins fact_records to ingestion_scopes on
// scope.active_generation_id, so facts on a superseded generation would be
// silently dropped from winners while still counting in fact_records.
type WinnersFactAnchor struct {
	ScopeID      string
	GenerationID string
}

// WinnersFindingFact is one synthetic impact finding fact. Facts sharing a
// canonical-key group collapse to a single winner at rebuild time; the
// distinct fact IDs within a group exercise the legacy read-time dedup the
// winners leg is compared against.
type WinnersFindingFact struct {
	FactID       string
	ScopeID      string
	GenerationID string
	Payload      map[string]any
}

// BuildWinnersFindingFacts deterministically builds total synthetic finding
// facts in groups of sourcesPerGroup, round-robined over anchors. Pure:
// same inputs always produce the same facts, so the winners table is
// reproducible run to run. Empty anchors or a non-positive total yield no
// facts rather than facts no active-facts join could ever match.
func BuildWinnersFindingFacts(anchors []WinnersFactAnchor, total, sourcesPerGroup int) []WinnersFindingFact {
	if len(anchors) == 0 || total <= 0 || sourcesPerGroup <= 0 {
		return nil
	}
	facts := make([]WinnersFindingFact, 0, total)
	for i := 0; i < total; i++ {
		group := i / sourcesPerGroup
		source := i % sourcesPerGroup
		anchor := anchors[i%len(anchors)]
		facts = append(facts, WinnersFindingFact{
			FactID:       fmt.Sprintf("winners-seed-fact-%07d", i),
			ScopeID:      anchor.ScopeID,
			GenerationID: anchor.GenerationID,
			Payload:      winnersFindingPayload(group, source),
		})
	}
	return facts
}

// winnersFindingPayload builds the deterministic payload for one source fact
// in a canonical-key group. Every field the rebuild's canonical-key SQL
// reads (cve/advisory/package/purl/product/match/version/range/status/
// repo/digest) is constant within a group and distinct across groups, so one
// group rebuilds to exactly one winner; fact_id and priority_score vary per
// source so the winner pick is deterministic. service/workload/environment
// arrays are non-empty so the grouped-inventory dimensions the winners flag
// enables answer with rows, not just non-503 empties.
func winnersFindingPayload(group, source int) map[string]any {
	cve := fmt.Sprintf("CVE-2026-%05d", group)
	advisory := fmt.Sprintf("GHSA-seed-%04d", group%2000)
	pkg := fmt.Sprintf("pkg:npm/seed-%04d@1.0.0", group%1000)
	status := "affected_exact"
	if group%3 == 2 {
		status = "affected_transitive"
	}
	score := (group*7 + source) % 100
	bucket := "low"
	if score >= 70 {
		bucket = "high"
	} else if score >= 40 {
		bucket = "medium"
	}
	return map[string]any{
		"finding_id":        fmt.Sprintf("finding:winners-seed-%05d", group),
		"cve_id":            cve,
		"advisory_id":       advisory,
		"package_id":        pkg,
		"purl":              pkg,
		"product_criteria":  fmt.Sprintf("seed-product-%04d", group%1000),
		"match_criteria_id": fmt.Sprintf("seed-match-%04d", group%1000),
		"observed_version":  "1.0.0",
		"requested_range":   "^1.0.0",
		"impact_status":     status,
		"repository_id":     fmt.Sprintf("repository:seed-%02d", group%25),
		"subject_digest":    fmt.Sprintf("sha256:%064d", group),
		"ecosystem":         "npm",
		"cvss_score":        4.0 + float64((group*13)%60)/10.0,
		"priority_score":    score,
		"priority_bucket":   bucket,
		"detection_profile": "precise",
		"match_reason":      "npm_semver_affected_range",
		"suppression_state": "active",
		"service_ids":       []string{fmt.Sprintf("seed-svc-%02d", group%12)},
		"workload_ids":      []string{fmt.Sprintf("seed-wl-%02d", group%8)},
		"environments":      []string{fmt.Sprintf("seed-env-%d", group%3)},
		"image_ref":         winnersSeedImageRef(group),
	}
}

// canonicalKeyFields projects the payload subset the rebuild's canonical-key
// SQL concatenates. The test uses it to prove the group structure; the row
// shaper keeps the full payload because the winner body select reads beyond
// the key (status, ecosystem, severity, service dimensions).
func canonicalKeyFields(payload map[string]any) map[string]any {
	fields := []string{
		"cve_id", "advisory_id", "package_id", "purl",
		"product_criteria", "match_criteria_id", "observed_version",
		"requested_range", "impact_status", "repository_id",
		"subject_digest",
	}
	out := make(map[string]any, len(fields))
	for _, key := range fields {
		out[key] = payload[key]
	}
	return out
}

// winnersFindingVersionedRows shapes the seeded findings into the rows the impact
// writer hands its supports step (supplychaincore.WriteSupplyChainImpactFindingRows):
// the same VersionedRow the production writer builds, carrying the finding payload
// verbatim. Split from the write so it stays unit-testable without a live Postgres.
func winnersFindingVersionedRows(facts []WinnersFindingFact, now time.Time) ([]factwrite.VersionedRow, error) {
	rows := make([]factwrite.VersionedRow, 0, len(facts))
	for _, f := range facts {
		payload, err := json.Marshal(f.Payload)
		if err != nil {
			return nil, fmt.Errorf("marshal winners payload for fact %s: %w", f.FactID, err)
		}
		rows = append(rows, factwrite.VersionedRow{
			FactID:           f.FactID,
			ScopeID:          f.ScopeID,
			GenerationID:     f.GenerationID,
			FactKind:         winnersSeedFactKind,
			StableFactKey:    f.FactID,
			SchemaVersion:    "1.0.0",
			SourceConfidence: "inferred",
			SourceSystem:     "synthetic",
			SourceFactKey:    f.FactID,
			ObservedAt:       now,
			IngestedAt:       now,
			Payload:          string(payload),
		})
	}
	return rows, nil
}

// SeedWinnersSupports writes the seeded findings through the production writer's own
// supports step in one transaction (#10880 PR-C2 o). The finding kind is no longer
// written to fact_records (a reject trigger refuses it), so the corpus the winners leg
// sweeps is the per-support table the maintainer's full resweep reads. The winners table
// itself is still derived by RebuildWinnersReadModel through the production rebuild
// port, never hand-written, so the leg cannot drift from the maintainer's derivation.
func SeedWinnersSupports(ctx context.Context, db *sql.DB, facts []WinnersFindingFact, now time.Time) error {
	rows, err := winnersFindingVersionedRows(facts, now)
	if err != nil {
		return err
	}
	tx, err := (pgstore.SupplyChainImpactBeginner{Beginner: pgstore.SQLDB{DB: db}}).BeginSupplyChainImpactTx(ctx)
	if err != nil {
		return fmt.Errorf("begin winners supports seed: %w", err)
	}
	if err := supplychaincore.WriteSupplyChainImpactFindingRows(ctx, tx, rows, nil); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("seed winners supports: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit winners supports seed: %w", err)
	}
	return nil
}

// SeedWinnersSupportsFromDSN opens its own handle for SeedWinnersSupports, as
// RebuildSeededWinners does for the rebuild.
func SeedWinnersSupportsFromDSN(ctx context.Context, postgresDSN string, facts []WinnersFindingFact) error {
	db, err := sql.Open("pgx", postgresDSN)
	if err != nil {
		return fmt.Errorf("open postgres for winners supports seed: %w", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping postgres for winners supports seed: %w", err)
	}
	return SeedWinnersSupports(ctx, db, facts, time.Now().UTC())
}

// RebuildWinnersReadModel reconciles the winners table to the seeded facts
// through the maintainer's own full resweep
// (SupplyChainImpactWinnersStore.ResweepWinners), the same port the ifa
// advisory-group drive uses for backfills and proofs. It returns the
// rebuild counts. Skipped (another resweep in flight) is an error here: no
// reducer runs beside this gate, so a skip would mean an unexpected writer
// and an unreconciled table.
func RebuildWinnersReadModel(ctx context.Context, db *sql.DB) (inserted, updated, deleted, unchanged int64, err error) {
	store := pgstore.NewSupplyChainImpactWinnersStore(pgstore.SQLDB{DB: db})
	result, err := store.ResweepWinners(ctx)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("rebuild supply chain impact winners: %w", err)
	}
	if result.Skipped {
		return 0, 0, 0, 0, fmt.Errorf("rebuild supply chain impact winners skipped: another resweep holds the lock")
	}
	return result.Inserted, result.Updated, result.Deleted, result.Unchanged, nil
}

// WinnersAnchorsFromPlan projects every plan scope onto its active
// generation, in plan order. Anchoring anywhere else would seed facts the
// rebuild's active-generation join drops.
func WinnersAnchorsFromPlan(plan SeedPlan) []WinnersFactAnchor {
	anchors := make([]WinnersFactAnchor, 0, len(plan.Scopes))
	for _, s := range plan.Scopes {
		anchors = append(anchors, WinnersFactAnchor{
			ScopeID:      s.ScopeID,
			GenerationID: s.ActiveGenerationID,
		})
	}
	return anchors
}

// RebuildSeededWinners opens the seeded Postgres, runs the winners rebuild
// through the production port, and proves the table is populated and
// watermarked. The handle is separate from the seed pool because the winners
// store takes database/sql, not pgxpool; it closes before the graph seed so
// no extra connection lingers through the sweep.
func RebuildSeededWinners(ctx context.Context, postgresDSN string, wantWinners int64) (inserted, updated, deleted, unchanged int64, err error) {
	db, err := sql.Open("pgx", postgresDSN)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("open postgres for winners rebuild: %w", err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PingContext(ctx); err != nil {
		return 0, 0, 0, 0, fmt.Errorf("ping postgres for winners rebuild: %w", err)
	}
	inserted, updated, deleted, unchanged, err = RebuildWinnersReadModel(ctx, db)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if err := VerifyWinnersSeeded(ctx, db, wantWinners); err != nil {
		return 0, 0, 0, 0, err
	}
	return inserted, updated, deleted, unchanged, nil
}

// ExpectedWinnerGroups is the number of winners the seeded facts must rebuild
// to: one canonical-key group rebuilds to exactly one winner, and
// BuildWinnersFindingFacts emits ceil(total / sourcesPerGroup) groups.
func ExpectedWinnerGroups(total, sourcesPerGroup int) int64 {
	if total <= 0 || sourcesPerGroup <= 0 {
		return 0
	}
	return int64((total + sourcesPerGroup - 1) / sourcesPerGroup)
}

// checkWinnersCount fails unless the winners table holds exactly the winners the
// seeded groups rebuild to. A count above zero is not enough: a partial rebuild
// would leave the winners leg measuring a smaller read model than the legacy
// leg reads.
func checkWinnersCount(got, want int64) error {
	if got != want {
		return fmt.Errorf("supply_chain_impact_canonical_winners holds %d rows, want %d (one per seeded canonical-key group)", got, want)
	}
	return nil
}

// VerifyWinnersSeeded fails unless the winners table holds exactly wantWinners rows and the
// resweep stamped its watermark. Both must hold for the winners leg to prove
// anything: rows without a watermark (or vice versa) mean a partial rebuild
// the freshness probe would refuse to serve from.
func VerifyWinnersSeeded(ctx context.Context, db *sql.DB, wantWinners int64) error {
	var winners int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_canonical_winners`).Scan(&winners); err != nil {
		return fmt.Errorf("count supply chain impact canonical winners: %w", err)
	}
	if winners == 0 {
		return fmt.Errorf("supply_chain_impact_canonical_winners holds no rows: the winners leg would sweep an empty read model")
	}
	if err := checkWinnersCount(winners, wantWinners); err != nil {
		return err
	}
	var watermark time.Time
	if err := db.QueryRowContext(ctx, SelectWinnersWatermarkQuery).Scan(&watermark); err != nil {
		return fmt.Errorf("read supply chain impact winners watermark: %w", err)
	}
	if watermark.IsZero() {
		return fmt.Errorf("supply chain impact winners watermark is zero: rebuild did not stamp")
	}
	return nil
}

// winnersSeedImageRef is the image reference of one seeded group: empty for every group but the first,
// which carries the reference the route coverage sweep reaches the supports_image read through
// (#10880 PR-C2 n). One group keeps the corpus the work budgets were measured on almost unchanged.
func winnersSeedImageRef(group int) string {
	if group == 0 {
		return WinnersCoverageImageRef
	}
	return ""
}

// WinnersCoverageImageRef is the image reference of group 0.
const WinnersCoverageImageRef = "registry.example/seed-00:1"

// WinnersKeeperInterval is the gate's stand-in for the reducer winners maintainer's cadence
// (defaultSupplyChainImpactWinnersInterval, 30 s, in reducer/supplychain/core). Production
// keeps the winners watermark inside WinnersFreshnessWindow (2 min) because the
// maintainer runs a keyed tick, which stamps the watermark whether or not a winner changed,
// every 30 s. No reducer runs beside this gate, so without a stand-in the watermark the seed
// stamped ages through the legacy leg, and the winners leg's count and inventory calls refuse
// with 503 "the winners read model is not fresh" (#11801).
const WinnersKeeperInterval = 30 * time.Second

// WinnersKeyedTicker is the production keyed tick: pgstore.SupplyChainImpactWinnersStore.
// It is exported so the command package can wire test stand-ins through
// NewWinnersWatermarkKeeperWithClock.
type WinnersKeyedTicker interface {
	ResweepWinnersKeyed(ctx context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error)
}

// WinnersWatermarkKeeper runs the maintainer's keyed tick between routes of the winners sweep,
// at most once per WinnersKeeperInterval. It runs only from SweepOptions.BeforeRoute, before a
// route's warmup and so before the work meter's Reset: the tick's statements are never charged
// to a route, and the idle background-statement check before the sweep still sees an idle
// stack. A tick that does not stamp is an error, because a sweep against an unstamped
// watermark would measure the 503 refusal, not the read model.
type WinnersWatermarkKeeper struct {
	ticker   WinnersKeyedTicker
	now      func() time.Time
	interval time.Duration
	log      io.Writer
	last     time.Time
	ticks    int
}

// newWinnersWatermarkKeeper builds a keeper over ticker with the production cadence.
func newWinnersWatermarkKeeper(ticker WinnersKeyedTicker, log io.Writer) *WinnersWatermarkKeeper {
	return &WinnersWatermarkKeeper{ticker: ticker, now: time.Now, interval: WinnersKeeperInterval, log: log}
}

// NewWinnersWatermarkKeeperWithClock builds a keeper over ticker with an
// injected clock, for the command package's sweep-wiring tests. Production
// wiring uses WinnersKeeperOpener, which reads the wall clock.
func NewWinnersWatermarkKeeperWithClock(ticker WinnersKeyedTicker, now func() time.Time, log io.Writer) *WinnersWatermarkKeeper {
	keeper := newWinnersWatermarkKeeper(ticker, log)
	keeper.now = now
	return keeper
}

// BeforeRoute stamps the watermark when no stamp has run yet or the last one is at least one
// interval old. It is not safe for concurrent use; the sequential sweep calls it from one
// goroutine.
func (k *WinnersWatermarkKeeper) BeforeRoute(ctx context.Context) error {
	now := k.now()
	if !k.last.IsZero() && now.Sub(k.last) < k.interval {
		return nil
	}
	result, err := k.ticker.ResweepWinnersKeyed(ctx)
	if err != nil {
		return fmt.Errorf("winners watermark keeper: keyed tick: %w", err)
	}
	switch {
	case result.Skipped:
		return fmt.Errorf("winners watermark keeper: the keyed tick skipped (stood_down=%t): another resweep holds the lock or a newer contract is stored, and no reducer runs beside this gate", result.StoodDown)
	case result.Bounded:
		return fmt.Errorf("winners watermark keeper: the keyed tick was bounded and left %d rows queued (dirty-log rows or staged marks): something is writing impact facts beside the gate, or a bounded collapse left staged marks", result.Remaining)
	case result.Watermark.IsZero():
		return fmt.Errorf("winners watermark keeper: the keyed tick committed no watermark")
	}
	k.last = now
	k.ticks++
	if k.ticks == 1 && k.log != nil {
		_, _ = fmt.Fprintf(k.log, "read-api-latency-gate: winners watermark keeper stamping every %s between routes (reducer maintainer stand-in; watermark %s)\n", k.interval, result.Watermark.UTC().Format(time.RFC3339))
	}
	return nil
}

// WinnersKeeperOpener is how sweepWithCoverage opens the winners leg's keeper; a test swaps it
// for a stand-in. TestSweepWithCoverageWiresTheKeeperOnTheWinnersLeg proves the generic sweep
// runs the keeper and TestSweepWithCoverageRunsTheKeeperInTheCoverageSweep proves the coverage
// sweep does.
var WinnersKeeperOpener = openWinnersWatermarkKeeper

// openWinnersWatermarkKeeper opens a database/sql handle for the production winners store (it
// takes database/sql, not pgxpool, as RebuildSeededWinners does) and returns a keeper over it
// with the handle's close function.
func openWinnersWatermarkKeeper(ctx context.Context, postgresDSN string, log io.Writer) (*WinnersWatermarkKeeper, func(), error) {
	db, err := sql.Open("pgx", postgresDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("open postgres for the winners watermark keeper: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("ping postgres for the winners watermark keeper: %w", err)
	}
	store := pgstore.NewSupplyChainImpactWinnersStore(pgstore.SQLDB{DB: db})
	return newWinnersWatermarkKeeper(store, log), func() { _ = db.Close() }, nil
}
