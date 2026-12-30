// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10901 landing replay (host-independent): distinct-key total-cost replay, staging-vs-direct with full collapse accounting and a pre-registered max regression bound
//eshu:readiness:env ESHU_POSTGRES_TEST_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/winners"
)

// Landing replay for eshu-hq/eshu#10901, host-independent half: the
// DISTINCT-KEY TOTAL-COST arm (adjudication condition 5). Same host, same
// run, two cells over the same mostly-distinct wave shape:
//
//   - cell "direct": the frozen pre-direction-C capture upsert
//     (hotkeyShimDirectUpsertSQL) once per statement.
//   - cell "staging": the production capture statement
//     (captureWinnersDirtyFactsSQL) once per statement plus ONE
//     collapseWinnersStaging tick transaction (GROUP BY merge-upsert plus
//     the seq-bounded delete) over the whole wave.
//
// Total system cost is writer statement time plus the amortized collapse
// (the merge-upsert and the delete ride inside the timed collapse
// transaction, not a SELECT-only probe). The wave is mostly distinct:
// every statement marks 162 fresh keys and re-marks 18 keys from its
// writer's first statement, so the collapse combines almost nothing and
// the staging cell pays the near-ceiling price. Writers are disjoint
// across writers (no shared hot row), isolating the combining cost from
// lock-wait effects.
//
// PRE-REGISTERED MAX REGRESSION BOUND (written before measuring):
// stagingTotal/directTotal <= 2.0. Rationale: the staging cell performs
// the same logical inserts as the direct cell through a cheaper statement
// (plain INSERT, no arbiter, no version bump), plus exactly one extra full
// pass over the wave (GROUP BY, merge-upsert, delete). A ratio above 2.0
// means the collapse costs more than the entire direct write path and the
// direction-C theory loses on distinct waves: fail closed, do not ship.
const (
	landingDistinctWriters            = 2
	landingDistinctStatementsPerWrite = 25
	landingDistinctFreshPerStatement  = 162
	landingDistinctRemarkPerStatement = 18

	landingDistinctKeysPerStatement = landingDistinctFreshPerStatement + landingDistinctRemarkPerStatement

	// landingDistinctMeasuredRounds is the even number of paired ABBA
	// rounds (staging->direct, direct->staging, direct->staging, staging->direct)
	// judged by median ratio (average of middle two) after one unmeasured
	// symmetric warmup round so both cells hold slot 0 equally often (#12184).
	landingDistinctMeasuredRounds = 4

	// landingDistinctMaxStagingToDirectRatio is the pre-registered
	// maximum regression bound for this gate. See the rationale above.
	landingDistinctMaxStagingToDirectRatio = 2.0
)

// landingDistinctKeys returns writer w's statement s keys in the given
// namespace: statement 0 marks all-fresh keys, later statements mark
// mostly-fresh keys plus a fixed re-mark tail from statement 0.
func landingDistinctKeys(namespace string, w, s int) []string {
	keys := make([]string, 0, landingDistinctKeysPerStatement)
	fresh := func(i int) string {
		return fmt.Sprintf("pkg:%s:%02d:%03d:%03d", namespace, w, s, i)
	}
	if s == 0 {
		for i := 0; i < landingDistinctKeysPerStatement; i++ {
			keys = append(keys, fresh(i))
		}
		return keys
	}
	for i := 0; i < landingDistinctFreshPerStatement; i++ {
		keys = append(keys, fresh(i))
	}
	for i := 0; i < landingDistinctRemarkPerStatement; i++ {
		keys = append(keys, fmt.Sprintf("pkg:%s:%02d:%03d:%03d", namespace, w, 0, i))
	}
	return keys
}

func TestSupplyChainImpactWinnersLandingDistinctTotalCostLive(t *testing.T) {
	ctx, database := winnersSettleGateDB(t)

	// Bootstrap seeds can stage residue through the capture triggers; the
	// production tick drains continuously, so absorb that residue in one
	// collapse before the baselines. Every wave below then measures exactly
	// its own marks.
	tx0, err := (postgres.SQLDB{DB: database}).Begin(ctx)
	if err != nil {
		t.Fatalf("begin bootstrap-residue drain: %v", err)
	}
	if _, err := winners.CollapseWinnersStaging(ctx, tx0, 0); err != nil {
		_ = tx0.Rollback()
		t.Fatalf("drain bootstrap residue: %v", err)
	}
	if err := tx0.Commit(); err != nil {
		t.Fatalf("commit bootstrap-residue drain: %v", err)
	}

	const repos, digest, cve = "repo:landing-distinct", "digest:landing-distinct", "CVE-2026-1107"
	sized := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = repos
		}
		return out
	}
	digests := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = digest
		}
		return out
	}
	cves := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = cve
		}
		return out
	}

	var failed atomic.Int64
	record := func(err error) {
		if err == nil {
			return
		}
		failed.Add(1)
		t.Errorf("landing distinct-cost accessor failed: %v", err)
	}
	isDeadlock := func(err error) bool {
		return err != nil && (strings.Contains(err.Error(), "40P01") ||
			strings.Contains(err.Error(), "deadlock detected"))
	}

	// runWave hammers stmt (direct upsert or staging capture) with disjoint
	// writers over the mostly-distinct layout and returns the per-statement
	// durations plus the total staged/marked row count.
	runWave := func(cell, namespace, stmt string) ([]time.Duration, int64) {
		var mu sync.Mutex
		var durs []time.Duration
		var marks atomic.Int64
		start := make(chan struct{})
		var workers sync.WaitGroup
		for w := 0; w < landingDistinctWriters; w++ {
			workers.Add(1)
			go func(w int) {
				defer workers.Done()
				<-start
				local := make([]time.Duration, 0, landingDistinctStatementsPerWrite)
				for s := 0; s < landingDistinctStatementsPerWrite; s++ {
					pkgs := landingDistinctKeys(namespace, w, s)
					begin := time.Now()
					res, err := database.ExecContext(ctx, stmt,
						pkgs, sized(len(pkgs)), digests(len(pkgs)), cves(len(pkgs)), cves(len(pkgs)))
					elapsed := time.Since(begin)
					if err != nil {
						if isDeadlock(err) {
							t.Errorf("landing distinct %s cell hit a lock-order cycle (40P01): %v", cell, err)
						}
						record(err)
						return
					}
					n, err := res.RowsAffected()
					if err != nil {
						record(err)
						return
					}
					marks.Add(n)
					local = append(local, elapsed)
				}
				mu.Lock()
				durs = append(durs, local...)
				mu.Unlock()
			}(w)
		}
		close(start)
		workers.Wait()
		return durs, marks.Load()
	}

	sumDurations := func(durs []time.Duration) time.Duration {
		var total time.Duration
		for _, d := range durs {
			total += d
		}
		return total
	}

	resetLog := func(cell string) {
		if got := winnersStagingDepthOf(t, ctx, database); got != 0 {
			t.Fatalf("staging holds %d rows after %s cell, want an empty queue", got, cell)
		}
		if _, err := database.ExecContext(ctx, `TRUNCATE supply_chain_impact_winners_dirty_log, supply_chain_impact_winners_dirty_staging`); err != nil {
			t.Fatalf("reset dirty log and staging after %s cell: %v", cell, err)
		}
	}

	const wantDistinctPerWriter = landingDistinctKeysPerStatement + (landingDistinctStatementsPerWrite-1)*landingDistinctFreshPerStatement

	type stagingCellResult struct {
		statements int
		marks      int64
		groups     int64
		writerSum  time.Duration
		collapse   time.Duration
		total      time.Duration
	}
	type directCellResult struct {
		statements int
		marks      int64
		total      time.Duration
	}

	runStagingCell := func(cell, namespace string) stagingCellResult {
		stagingBase, _ := winnersLogVersionsOf(t, ctx, database)
		stagingDurs, stagingMarks := runWave(cell, namespace, winners.CaptureWinnersDirtyFactsSQL)
		if failed.Load() != 0 {
			t.Fatalf("%s wave: %d accessor(s) failed", cell, failed.Load())
		}
		stagingWriterSum := sumDurations(stagingDurs)
		collapseBegin := time.Now()
		tx, err := (postgres.SQLDB{DB: database}).Begin(ctx)
		if err != nil {
			t.Fatalf("begin %s collapse: %v", cell, err)
		}
		outcome, err := winners.CollapseWinnersStaging(ctx, tx, 0)
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s collapse: %v", cell, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit %s collapse: %v", cell, err)
		}
		collapseElapsed := time.Since(collapseBegin)
		stagingVersions, _ := winnersLogVersionsOf(t, ctx, database)
		if stagingVersions-stagingBase != stagingMarks {
			t.Fatalf("%s conservation broken: log version growth = %d, want %d staged marks", cell, stagingVersions-stagingBase, stagingMarks)
		}
		if outcome.Rows != stagingMarks || outcome.Groups != int64(landingDistinctWriters*wantDistinctPerWriter) {
			t.Fatalf("%s collapse outcome = %+v, want {groups %d, rows %d}",
				cell, outcome, landingDistinctWriters*wantDistinctPerWriter, stagingMarks)
		}
		resetLog(cell)
		return stagingCellResult{
			statements: len(stagingDurs),
			marks:      stagingMarks,
			groups:     outcome.Groups,
			writerSum:  stagingWriterSum,
			collapse:   collapseElapsed,
			total:      stagingWriterSum + collapseElapsed,
		}
	}

	runDirectCell := func(cell, namespace string) directCellResult {
		directBase, _ := winnersLogVersionsOf(t, ctx, database)
		directDurs, directMarks := runWave(cell, namespace, hotkeyShimDirectUpsertSQL)
		if failed.Load() != 0 {
			t.Fatalf("%s wave: %d accessor(s) failed", cell, failed.Load())
		}
		directVersions, _ := winnersLogVersionsOf(t, ctx, database)
		if directVersions-directBase != directMarks {
			t.Fatalf("%s conservation broken: log version growth = %d, want %d upserted marks", cell, directVersions-directBase, directMarks)
		}
		directTotal := sumDurations(directDurs)
		resetLog(cell)
		return directCellResult{
			statements: len(directDurs),
			marks:      directMarks,
			total:      directTotal,
		}
	}

	// Symmetric unmeasured warmup (#12184): open both pool backends and warm
	// relcache, catalog, and buffer state for both staging+collapse and direct
	// paths after ApplyBootstrap while still checking every correctness invariant.
	warmupStaging := runStagingCell("warmup-staging", "landing-warmup-staging")
	warmupDirect := runDirectCell("warmup-direct", "landing-warmup-direct")
	if warmupStaging.marks != warmupDirect.marks {
		t.Fatalf("warmup wave mismatch: staging marks = %d, direct marks = %d; the cells did different logical work",
			warmupStaging.marks, warmupDirect.marks)
	}
	t.Logf("landing_distinct warmup writers=%d statements=%d marks=%d groups=%d writer_sum=%s (%.6fs) collapse=%s (%.6fs) staging_total=%s (%.6fs) direct_total=%s (%.6fs) ratio=%.3f",
		landingDistinctWriters, warmupStaging.statements, warmupStaging.marks, warmupStaging.groups,
		warmupStaging.writerSum, warmupStaging.writerSum.Seconds(),
		warmupStaging.collapse, warmupStaging.collapse.Seconds(),
		warmupStaging.total, warmupStaging.total.Seconds(),
		warmupDirect.total, warmupDirect.total.Seconds(),
		float64(warmupStaging.total)/float64(warmupDirect.total))

	// Measured paired rounds with balanced ABBA cell order (#12184):
	// rounds 0 & 3: staging -> direct, rounds 1 & 2: direct -> staging.
	rounds := make([]landingDistinctRound, 0, landingDistinctMeasuredRounds)
	var measuredMarks int64
	for r := 0; r < landingDistinctMeasuredRounds; r++ {
		stagingCell := fmt.Sprintf("r%d-staging", r)
		directCell := fmt.Sprintf("r%d-direct", r)
		stagingNS := fmt.Sprintf("landing-r%d-staging", r)
		directNS := fmt.Sprintf("landing-r%d-direct", r)

		var (
			order   string
			staging stagingCellResult
			direct  directCellResult
		)
		if r == 0 || r == 3 {
			order = "staging_first"
			staging = runStagingCell(stagingCell, stagingNS)
			direct = runDirectCell(directCell, directNS)
		} else {
			order = "direct_first"
			direct = runDirectCell(directCell, directNS)
			staging = runStagingCell(stagingCell, stagingNS)
		}
		if staging.marks != direct.marks {
			t.Fatalf("round %d wave mismatch: staging marks = %d, direct marks = %d; the cells did different logical work",
				r, staging.marks, direct.marks)
		}
		if r == 0 {
			measuredMarks = staging.marks
		} else if staging.marks != measuredMarks {
			t.Fatalf("round %d marks = %d, want %d matching round 0", r, staging.marks, measuredMarks)
		}
		roundRatio := float64(staging.total) / float64(direct.total)
		t.Logf("landing_distinct round=%d order=%s writers=%d statements=%d marks=%d groups=%d writer_sum=%s (%.6fs) collapse=%s (%.6fs) staging_total=%s (%.6fs) direct_total=%s (%.6fs) ratio=%.3f",
			r, order, landingDistinctWriters, staging.statements, staging.marks, staging.groups,
			staging.writerSum, staging.writerSum.Seconds(),
			staging.collapse, staging.collapse.Seconds(),
			staging.total, staging.total.Seconds(),
			direct.total, direct.total.Seconds(),
			roundRatio)
		rounds = append(rounds, landingDistinctRound{
			stagingTotal: staging.total,
			directTotal:  direct.total,
		})
	}

	verdict := judgeLandingDistinctRounds(rounds, landingDistinctMaxStagingToDirectRatio)
	formattedRatios := make([]string, len(verdict.ratios))
	for i, r := range verdict.ratios {
		formattedRatios[i] = fmt.Sprintf("%.3f", r)
	}
	t.Logf("landing_distinct verdict rounds=%d median_ratio=%.3f bound=%.2f ratios=[%s] kill=%t marks=%d",
		len(rounds), verdict.medianRatio, landingDistinctMaxStagingToDirectRatio,
		strings.Join(formattedRatios, " "), verdict.kill, measuredMarks)
	if verdict.kill {
		if verdict.reason != "" {
			t.Errorf("landing_distinct KILL (%s): median ratio %.3f bound %.2f",
				verdict.reason, verdict.medianRatio, landingDistinctMaxStagingToDirectRatio)
			return
		}
		t.Errorf("landing_distinct KILL: median staging/direct ratio %.3f across %d rounds exceeds %.2fx bound (ratios=[%s]): direction C loses on distinct waves beyond the pre-registered bound",
			verdict.medianRatio, len(rounds), landingDistinctMaxStagingToDirectRatio, strings.Join(formattedRatios, " "))
	}
}
