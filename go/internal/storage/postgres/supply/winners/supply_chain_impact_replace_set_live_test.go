// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplywinners "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// Issue #6831: the supply-chain impact writer must treat each pass's finding
// set as the complete truth for its (scope, generation). A finding an earlier
// pass emitted that the current pass no longer derives -- the repo-less twin a
// pass without repository anchoring evidence produced -- must be tombstoned,
// or it stays visible on the query surface forever and defeats a suppression
// scoped to the anchored repository.
const (
	replaceSetLiveScope      = "scope:6831:replace-set"
	replaceSetLiveGeneration = "generation:6831:replace-set"
	replaceSetLiveCVE        = "CVE-2026-68310"
	replaceSetLivePackage    = "pkg:deb/debian/openssl"
	replaceSetLiveRepository = "repository:r_6831_anchor"
)

func TestSupplyChainImpactWriterRetractsSupersededFindingsLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	writer := replaceSetWriter(db)

	repoLess := replaceSetFinding("")
	anchored := replaceSetFinding(replaceSetLiveRepository)
	other := replaceSetFinding("")
	other.PackageID = "pkg:deb/debian/zlib"

	first := replaceSetWrite("intent:6831:first", repoLess, other)
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, first); err != nil {
		t.Fatalf("first write: %v", err)
	}
	second := replaceSetWrite("intent:6831:second", anchored)
	result, err := writer.WriteSupplyChainImpactFindings(ctx, second)
	if err != nil {
		t.Fatalf("second write: %v", err)
	}
	active := replaceSetActiveRepositories(t, ctx, db)
	if len(active) != 1 || active[0] != replaceSetLiveRepository {
		t.Fatalf("active support repositories = %q, want only %q", active, replaceSetLiveRepository)
	}
	// The retraction deletes superseded supports instead of tombstoning
	// finding rows, so only the anchored finding's support survives the
	// second pass; FactsRetracted below proves the two deletions.
	if got := replaceSetSupportsCount(t, ctx, db); got != 1 {
		t.Fatalf("support rows = %d, want 1 (only the anchored finding's support survives)", got)
	}

	// The legacy finding list reads fact_records, which the C2 writer no
	// longer writes, so query truth goes through the winners read model: the
	// production resweep rebuilds it from the supports the passes wrote.
	if err := supplywinners.NewSupplyChainImpactWinnersStore(postgres.SQLDB{DB: db}).RebuildAllWinners(ctx); err != nil {
		t.Fatalf("rebuild winners: %v", err)
	}
	rows, err := db.QueryContext(ctx, `
SELECT repository_id
FROM supply_chain_impact_canonical_winners
WHERE cve_id = $1`, replaceSetLiveCVE)
	if err != nil {
		t.Fatalf("query winners: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var winnerRepos []string
	for rows.Next() {
		var repo string
		if err := rows.Scan(&repo); err != nil {
			t.Fatalf("scan winner repo: %v", err)
		}
		winnerRepos = append(winnerRepos, repo)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate winner repos: %v", err)
	}
	if len(winnerRepos) != 1 || winnerRepos[0] != replaceSetLiveRepository {
		t.Fatalf("winner repositories = %q, want only %q", winnerRepos, replaceSetLiveRepository)
	}
	if result.FactsRetracted != 2 {
		t.Fatalf("FactsRetracted = %d, want 2 (repo-less twin + dropped package)", result.FactsRetracted)
	}

	// Re-emitting a retracted finding revives it: the upsert resets
	// is_tombstone, and the absent anchored row is retracted in turn. The
	// re-emit is a fresh pass (a fresher token), not a replay of `first`: a
	// replay of an older pass is rejected by the fencing admission (#7142).
	reemit := replaceSetWrite("intent:6831:reemit", repoLess, other)
	if _, err := writer.WriteSupplyChainImpactFindings(ctx, reemit); err != nil {
		t.Fatalf("re-emit write: %v", err)
	}
	active = replaceSetActiveRepositories(t, ctx, db)
	if len(active) != 2 || active[0] != "" || active[1] != "" {
		t.Fatalf("active repositories after re-emit = %q, want the two repo-less rows", active)
	}
}

func TestSupplyChainImpactWriterRetractionIsIdempotentLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	writer := replaceSetWriter(db)
	write := replaceSetWrite("intent:6831:replay", replaceSetFinding(replaceSetLiveRepository))

	for attempt := 1; attempt <= 2; attempt++ {
		result, err := writer.WriteSupplyChainImpactFindings(ctx, write)
		if err != nil {
			t.Fatalf("write attempt %d: %v", attempt, err)
		}
		if result.FactsRetracted != 0 {
			t.Fatalf("attempt %d FactsRetracted = %d, want 0 (the identical write value re-executed, same token)", attempt, result.FactsRetracted)
		}
	}
	if active := replaceSetActiveRepositories(t, ctx, db); len(active) != 1 {
		t.Fatalf("active rows after replay = %q, want 1", active)
	}
}

func TestSupplyChainImpactWriterRetractionHonorsBoundaryLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	writer := replaceSetWriter(db)

	// A row carrying a higher fencing token than this writer's pass was
	// written by a fresher writer and must never be retracted by this one. The
	// pass takes its token from replaceSetNextToken, so plant one far above it.
	// The frozen finding rows run in a scoped
	// postgresproof.SeedFindingFacts window: the proof database stays armed
	// and a raw finding-fact insert would raise 55000 outside it, while the
	// writer pass under test runs armed. The other-kind row needs no window
	// but rides along.
	postgresproof.SeedFindingFacts(t, db, func() {
		replaceSetPlantRow(t, ctx, db, "fenced", replaceSetLiveScope, replaceSetLiveGeneration,
			facts.ReducerSupplyChainImpactFindingFactKind, replaceSetNextToken()+1_000_000)
		// Rows outside the (scope, generation, fact_kind) conflict domain are
		// never this pass's to retract.
		replaceSetPlantRow(t, ctx, db, "other-kind", replaceSetLiveScope, replaceSetLiveGeneration,
			"reducer_other_finding", 0)
		replaceSetPlantRow(t, ctx, db, "other-generation", replaceSetLiveScope, replaceSetLiveGeneration+":prior",
			facts.ReducerSupplyChainImpactFindingFactKind, 0)
	})

	if _, err := writer.WriteSupplyChainImpactFindings(ctx,
		replaceSetWrite("intent:6831:boundary", replaceSetFinding(replaceSetLiveRepository))); err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, factID := range []string{"fenced", "other-kind", "other-generation"} {
		if replaceSetIsTombstone(t, ctx, db, factID) {
			t.Fatalf("row %q was retracted; it is outside this pass's fenced conflict domain", factID)
		}
	}
}

func TestSupplyChainImpactWriterPartialEvidenceSkipsRetractionLive(t *testing.T) {
	ctx, db := openReplaceSetLiveDB(t)
	writer := replaceSetWriter(db)

	if _, err := writer.WriteSupplyChainImpactFindings(ctx,
		replaceSetWrite("intent:6831:full", replaceSetFinding(""))); err != nil {
		t.Fatalf("full write: %v", err)
	}
	// A pass whose active-evidence expansion was truncated has not seen the
	// whole evidence set, so its finding set is not authoritative: absent
	// rows must stay visible rather than be hidden by a bounded load.
	partial := replaceSetWrite("intent:6831:partial", replaceSetFinding(replaceSetLiveRepository))
	partial.PartialEvidence = true
	result, err := writer.WriteSupplyChainImpactFindings(ctx, partial)
	if err != nil {
		t.Fatalf("partial write: %v", err)
	}
	if result.FactsRetracted != 0 {
		t.Fatalf("partial pass FactsRetracted = %d, want 0", result.FactsRetracted)
	}
	if active := replaceSetActiveRepositories(t, ctx, db); len(active) != 2 {
		t.Fatalf("active rows after partial pass = %q, want 2", active)
	}
}

func openReplaceSetLiveDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	// Route the proof through the family switch explicitly; the disposable
	// database itself resolves inside the opener.
	_ = supplyChainImpactLiveDSN(t, "#6831 replace-set proof")
	// #11488: the B3a guard matrix runs seven sequential 10,000-row writer
	// passes (plus snapshots and xmin counts) under this one context. Measured
	// locally: ~17 s of passes without -race, 45.7 s for the test under -race;
	// the CI contention job (slower shared runner, same -race binary) expired
	// the old 60 s budget on the sixth pass. The supports statement itself is
	// healthy (indexed 10k-row SELECT in ~0.44 s, identical-replay upsert in
	// ~0.7 s, no lock waits), so the budget, not the plan, was wrong. Five
	// minutes is ~6x the local -race measurement, matching the 5-minute
	// precedent of the other long live proofs.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	db := openAdvisorySuppressionIsolatedDB(t)
	t.Cleanup(func() { _ = db.Close() })
	replaceSetSeedScope(t, ctx, db)
	return ctx, db
}

func replaceSetFinding(repositoryID string) supplychaincore.SupplyChainImpactFinding {
	return supplychaincore.SupplyChainImpactFinding{
		CVEID:           replaceSetLiveCVE,
		PackageID:       replaceSetLivePackage,
		Ecosystem:       "deb",
		ObservedVersion: "3.0.11-1",
		Status:          supplychaincore.SupplyChainImpactAffectedExact,
		RepositoryID:    repositoryID,
	}
}

// replaceSetTokens hands out strictly increasing fencing tokens (#7142), like
// the production sequence, so passes built one after another are fresher than
// the ones before them and the historical "last pass wins" expectations hold.
var replaceSetTokens atomic.Int64

// replaceSetNextToken returns the next test fencing token.
func replaceSetNextToken() int64 { return replaceSetTokens.Add(1) }

func replaceSetWrite(intentID string, findings ...supplychaincore.SupplyChainImpactFinding) supplychaincore.SupplyChainImpactWrite {
	return supplychaincore.SupplyChainImpactWrite{
		FencingToken: replaceSetNextToken(),
		IntentID:     intentID,
		ScopeID:      replaceSetLiveScope,
		GenerationID: replaceSetLiveGeneration,
		SourceSystem: "vulnerability_intelligence",
		Cause:        "synthetic #6831 replace-set proof",
		Findings:     findings,
	}
}
