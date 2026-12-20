// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// timeRekeyStatement runs statement for scope in a rolled-back transaction at
// the link's settings with a 60 s statement timeout, and returns its wall
// time and whether the timeout cancelled it.
func (l *ledgerDB) timeRekeyStatement(t *testing.T, statement, scopeID string) (time.Duration, bool) {
	t.Helper()
	tx, err := l.raw.BeginTx(l.ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, s := range []string{
		`SET LOCAL work_mem = '256MB'`, `SET LOCAL plan_cache_mode = force_custom_plan`, `SET LOCAL statement_timeout = '60s'`,
	} {
		if _, err := tx.ExecContext(l.ctx, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	began := time.Now()
	_, err = tx.ExecContext(l.ctx, statement, scopeID, scopeID+"-g1", scopeID+"-g0", linksfreshnessstore.DigestVersion, time.Now())
	elapsed := time.Since(began)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return elapsed, true
	}
	if err != nil {
		t.Fatalf("statement: %v", err)
	}
	return elapsed, false
}

// rekeyREDRounds is the paired-round count for the RED arms below. Using
// median(absent)/median(fresh) across three alternating rounds tolerates one
// outlier sample in either arm (for example a single slow fresh arm,
// eshu-hq/eshu#12510) regardless of round order, while the 2.0 gate stays put:
// two of three absent samples must still exceed 2x two of three fresh samples.
const rekeyREDRounds = 3

type rekeyMeasurement struct {
	pairedMedian   float64
	armMedianRatio float64
	absentTimedOut bool
}

func medianDuration(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func summarizeRekeyRounds(absents, freshes []float64) rekeyMeasurement {
	ratios := make([]float64, len(absents))
	for i := range absents {
		ratios[i] = absents[i] / freshes[i]
	}
	return rekeyMeasurement{
		pairedMedian:   medianDuration(ratios),
		armMedianRatio: medianDuration(absents) / medianDuration(freshes),
	}
}

// rekeyMeasure times statement on a re-keyed scope with its statistics absent
// and fresh, rounds times, first mover alternating (round 0 runs absent
// first), and returns both the paired median of absent/fresh and the ratio of
// per-arm medians (median(absent)/median(fresh)), plus whether any absent run
// timed out. A fresh-arm timeout fails the test immediately rather than
// returning absentTimedOut=true, so an extreme fresh outlier can never count as
// a RED pass or misattribute a timeout to the absent arm.
func (l *ledgerDB) rekeyMeasure(t *testing.T, statement, scopeID string, rounds int) rekeyMeasurement {
	t.Helper()
	var absents, freshes []float64
	for round := range rounds {
		times := map[string]time.Duration{}
		order := []string{"absent", "fresh"}
		if round%2 == 1 {
			order = []string{"fresh", "absent"}
		}
		for _, state := range order {
			l.plantStats(t, state, scopeID, 0)
			elapsed, timedOut := l.timeRekeyStatement(t, statement, scopeID)
			if timedOut {
				if state == "fresh" {
					t.Fatalf("round %d (%s first): fresh arm timed out after %s host[%s]; round measures nothing", round, order[0], elapsed, hostSnapshot())
				}
				t.Logf("round %d (%s first): absent timed out after %s host[%s]", round, order[0], elapsed, hostSnapshot())
				return rekeyMeasurement{absentTimedOut: true}
			}
			times[state] = elapsed
		}
		absentSec := times["absent"].Seconds()
		freshSec := times["fresh"].Seconds()
		ratio := absentSec / freshSec
		t.Logf("round %d (%s first): absent %s, fresh %s, ratio %.2f host[%s]", round, order[0], times["absent"], times["fresh"], ratio, hostSnapshot())
		absents = append(absents, absentSec)
		freshes = append(freshes, freshSec)
	}
	return summarizeRekeyRounds(absents, freshes)
}

// TestRekeyREDMeasurementToleratesOneSlowFreshOutlier deterministically proves
// the #12510 one-outlier tolerance claim using the failing job 149627061784
// sample (absent 5.93s, fresh 7.13s, single-round ratio 0.83) alongside normal
// CI samples (absent ~6.19-6.69s, fresh ~2.42-2.51s): the old 1-round check
// falls under 2.0 while the 3-round per-arm median stays above 2.0 regardless
// of which round holds the outlier, yet two slow fresh samples or a fast
// statement still fall at or below 2.0.
func TestRekeyREDMeasurementToleratesOneSlowFreshOutlier(t *testing.T) {
	// Old 1-round RED check reproduces the #12510 false red (ratio 0.83 <= 2.0).
	single := summarizeRekeyRounds([]float64{5.93}, []float64{7.13})
	if single.armMedianRatio > 2.0 || single.pairedMedian > 2.0 {
		t.Fatalf("single-round #12510 sample ratios = (arm %.2f, paired %.2f), want <= 2.0", single.armMedianRatio, single.pairedMedian)
	}

	// One slow fresh sample in any of the three rounds stays above 2.0, even
	// when another round has a lower absent sample (e.g. 4.28s fresh-first).
	for name, tc := range map[string]struct {
		absents []float64
		freshes []float64
	}{
		"outlier_round_0":                 {absents: []float64{5.93, 6.19, 6.69}, freshes: []float64{7.13, 2.42, 2.51}},
		"outlier_round_1":                 {absents: []float64{6.19, 5.93, 6.69}, freshes: []float64{2.42, 7.13, 2.51}},
		"outlier_round_2":                 {absents: []float64{6.19, 6.69, 5.93}, freshes: []float64{2.42, 2.51, 7.13}},
		"outlier_plus_warm_absent_round1": {absents: []float64{5.93, 4.28, 6.35}, freshes: []float64{7.13, 2.22, 2.33}},
	} {
		t.Run(name, func(t *testing.T) {
			got := summarizeRekeyRounds(tc.absents, tc.freshes)
			if got.armMedianRatio <= 2.0 {
				t.Fatalf("%s: armMedianRatio = %.2f, want > 2.0", name, got.armMedianRatio)
			}
		})
	}

	// Gate sensitivity stays unrelaxed: two slow fresh samples or a fast
	// statement (ratio ~1.0) must still stay <= 2.0 so the RED arm catches them.
	twoOutliers := summarizeRekeyRounds([]float64{5.93, 6.19, 6.69}, []float64{7.13, 7.13, 2.42})
	if twoOutliers.armMedianRatio > 2.0 {
		t.Fatalf("two slow fresh samples armMedianRatio = %.2f, want <= 2.0", twoOutliers.armMedianRatio)
	}
	fastStmt := summarizeRekeyRounds([]float64{1.10, 1.15, 1.12}, []float64{1.12, 1.14, 1.10})
	if fastStmt.armMedianRatio > 2.0 {
		t.Fatalf("fast statement armMedianRatio = %.2f, want <= 2.0", fastStmt.armMedianRatio)
	}
}

// TestRekeyLinkIsBoundedUnderAbsentStatistics is P2 of arbiter ruling
// arb-7127-g8: the worst case, a link that drops every key of a 45,000-key
// scope and adds as many new ones, with the scope absent from the
// statistics. Gate: paired median of absent over fresh at most 2.0 over five
// interleaved rounds, first mover alternating, 60 s statement timeout. RED:
// the frozen shipped statement times out or breaks median(absent)/median(fresh)
// over three alternating rounds, and form (i) breaks median(absent)/median(fresh)
// over three alternating rounds. Comparing per-arm medians over three rounds
// (instead of a single paired round) tolerates one slow fresh sample regardless
// of round order (eshu-hq/eshu#12510); the 2.0 gate is unchanged, and because
// round 0 runs absent first, the shipped arm still returns on its first
// absent timeout, so the extra rounds cost nothing in the usual timeout case.
func TestRekeyLinkIsBoundedUnderAbsentStatistics(t *testing.T) {
	l := openLedgerDB(t)
	l.exec(t, `ALTER TABLE changed_since_key_state SET (autovacuum_enabled = false)`)
	t.Cleanup(func() { _, _ = l.raw.ExecContext(l.ctx, `ANALYZE changed_since_key_state`) })
	for i := range 20 {
		l.exec(t, `
INSERT INTO changed_since_key_state (scope_id, fact_category, stable_fact_key, fact_kind, state)
SELECT $1, 'content_entities', 'ent:' || k, 'content_entity', sha256(($1 || k)::bytea)
FROM generate_series(1, 5000) AS k`, "filler-"+string(rune('a'+i)))
	}
	const keys = 45000
	w := linksfreshnessstore.NewLinkWriter(l.store)
	l.seedRekeyScope(t, w, "rekey", keys, keys)

	p2 := l.rekeyMeasure(t, linksfreshnessstore.IncrementalLinkSQL, "rekey", 5)
	if p2.absentTimedOut {
		t.Fatal("the shipped statement timed out at 60s with the scope absent from the statistics")
	}
	t.Logf("P2: paired median absent/fresh = %.2f (gate 2.0)", p2.pairedMedian)
	if p2.pairedMedian > 2.0 {
		t.Errorf("P2: paired median absent/fresh = %.2f, want at most 2.0", p2.pairedMedian)
	}

	// RED: the frozen pre-fix statement must time out or break the per-arm median ratio.
	if red := l.rekeyMeasure(t, shippedIncrementalLinkSQL, "rekey", rekeyREDRounds); !red.absentTimedOut && red.armMedianRatio <= 2.0 {
		t.Errorf("the frozen shipped statement stayed within the gate (arm-median ratio %.2f, paired %.2f); P2 cannot see the stall", red.armMedianRatio, red.pairedMedian)
	} else {
		t.Logf("RED shipped: timed out %v, arm-median ratio %.2f (paired %.2f)", red.absentTimedOut, red.armMedianRatio, red.pairedMedian)
	}
	if f := formI(t); f != "" {
		if red := l.rekeyMeasure(t, f, "rekey", rekeyREDRounds); !red.absentTimedOut && red.armMedianRatio <= 2.0 {
			t.Errorf("form (i) stayed within the gate (arm-median ratio %.2f, paired %.2f); P2 cannot see its per-row filter", red.armMedianRatio, red.pairedMedian)
		} else {
			t.Logf("RED form (i): timed out %v, arm-median ratio %.2f (paired %.2f)", red.absentTimedOut, red.armMedianRatio, red.pairedMedian)
		}
	}
}
