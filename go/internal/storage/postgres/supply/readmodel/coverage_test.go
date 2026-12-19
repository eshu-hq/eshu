// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestScanningAlertCoverageSweepEligibility pins the #12785 fail-closed
// matrix at the predicate level: only an explicit complete,
// whole-generation, zero-quarantine, untruncated verdict may sweep.
func TestScanningAlertCoverageSweepEligibility(t *testing.T) {
	t.Parallel()
	base := ScanningAlertCoverage{
		AlertKind: AlertKindCodeScanning, Provider: "github",
		State: CoverageStateComplete, WholeGeneration: true,
	}
	cases := []struct {
		name   string
		mutate func(*ScanningAlertCoverage)
		want   bool
	}{
		{"proven complete whole generation", func(c *ScanningAlertCoverage) {}, true},
		{"partial generation", func(c *ScanningAlertCoverage) { c.State = CoverageStateIncomplete }, false},
		{"page capped truncated", func(c *ScanningAlertCoverage) { c.Truncated = true }, false},
		{"incomplete reasons present", func(c *ScanningAlertCoverage) { c.IncompleteReasons = []string{"page_cap"} }, false},
		{"unstamped legacy", func(c *ScanningAlertCoverage) { c.State = "" }, false},
		{"quarantined rows present", func(c *ScanningAlertCoverage) { c.QuarantineCount = 1 }, false},
		{"single partition write", func(c *ScanningAlertCoverage) { c.WholeGeneration = false }, false},
		{"missing provider", func(c *ScanningAlertCoverage) { c.Provider = "" }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := base
			tc.mutate(&c)
			if got := c.sweepEligible(); got != tc.want {
				t.Fatalf("sweepEligible(%+v) = %v, want %v", c, got, tc.want)
			}
		})
	}
}

// TestNormalizeScanningAlertCoverageRejectsUnknownState proves a coverage
// stamp outside the complete/incomplete vocabulary fails the write instead
// of being silently treated as either.
func TestNormalizeScanningAlertCoverageRejectsUnknownState(t *testing.T) {
	t.Parallel()
	_, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{{
		Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
		Provider: "github", State: "mostly_complete",
	}}, "gen-1")
	if err == nil || !strings.Contains(err.Error(), "mostly_complete") {
		t.Fatalf("error = %v, want it to name the unknown coverage_state", err)
	}
}

// TestSweepPredicateCarriesFenceProof guards the arbiter constraint: the
// sweep must never be a bare generation mismatch — the generation-aware
// fencing predicate and the canonical/legacy split are part of both the
// delete and the retained-count statements.
func TestSweepPredicateCarriesFenceProof(t *testing.T) {
	t.Parallel()
	for _, pred := range []string{sweepPredicate(true, false), sweepPredicate(false, false)} {
		for _, want := range []string{
			"t.generation_id <> $4",
			"coalesce(t.generation_id, '') <> $4",
			`COLLATE "C"`,
			"t.alert_kind = $2",
			"t.provider = $3",
		} {
			if !strings.Contains(pred, want) {
				t.Errorf("sweep predicate missing %q:\n%s", want, pred)
			}
		}
	}
	if !strings.Contains(sweepPredicate(true, false), "LIKE 'repository:%'") || strings.Contains(sweepPredicate(true, false), "NOT LIKE") {
		t.Errorf("canonical sweep must only match canonical rows:\n%s", sweepPredicate(true, false))
	}
	if !strings.Contains(sweepPredicate(false, false), "NOT LIKE 'repository:%'") {
		t.Errorf("legacy count must only match uncanonicalized rows:\n%s", sweepPredicate(false, false))
	}
	if excluded := sweepPredicate(true, true); !strings.Contains(excluded, "NOT EXISTS") || !strings.Contains(excluded, "UNNEST($7::text[], $8::text[])") {
		t.Errorf("excluded sweep must keep the write's own keys:\n%s", excluded)
	}
}

func TestNormalizeScanningAlertCoverageValidationAndDedup(t *testing.T) {
	t.Parallel()
	if _, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{{
		Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: "dependabot", Provider: "github", State: CoverageStateComplete,
	}}, "gen-1"); err == nil {
		t.Fatal("unknown alert_kind must error")
	}
	if _, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{{
		Fence: Fence{Token: 1}, AlertKind: AlertKindCodeScanning, Provider: "github", State: CoverageStateComplete,
	}}, "gen-1"); err == nil {
		t.Fatal("missing observed_at fence must error")
	}
	t2 := testTime.Add(time.Minute)
	got, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{
		{Fence: Fence{Token: 2, ObservedAt: t2}, AlertKind: AlertKindCodeScanning, Provider: "github", State: CoverageStateIncomplete, IncompleteReasons: []string{" ", "page_cap"}},
		{Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning, Provider: "github", State: CoverageStateComplete},
	}, "gen-1")
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(got) != 1 || got[0].State != CoverageStateIncomplete || !slices.Equal(got[0].IncompleteReasons, []string{"page_cap"}) {
		t.Fatalf("dedup kept wrong winner or blank reason: %+v", got)
	}
	got2, err := normalizeScanningAlertCoverage([]ScanningAlertCoverage{
		{Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning, Provider: "github", State: CoverageStateComplete},
		{Fence: Fence{Token: 2, ObservedAt: t2}, AlertKind: AlertKindCodeScanning, Provider: "github", State: CoverageStateIncomplete},
	}, "gen-1")
	if err != nil || len(got2) != 1 || got2[0].State != CoverageStateIncomplete {
		t.Fatalf("dedup older-then-newer kept wrong winner: %+v err=%v", got2, err)
	}
}

type fakeCovRows struct {
	vals []any
	done bool
}

func (r *fakeCovRows) Next() bool {
	if r.done || r.vals == nil {
		return false
	}
	r.done = true
	return true
}

func (r *fakeCovRows) Scan(dest ...any) error {
	for i := range dest {
		switch d := dest[i].(type) {
		case *sql.NullString:
			*d = sql.NullString{String: r.vals[i].(string), Valid: true}
		case *int64:
			*d = r.vals[i].(int64)
		}
	}
	return nil
}

func (r *fakeCovRows) Err() error   { return nil }
func (r *fakeCovRows) Close() error { return nil }

type fakeCovTx struct {
	failMatch  string
	failErr    error
	covUpserts int64
	lastArgs   []any
}

func (t *fakeCovTx) Begin(context.Context) (db.Transaction, error) { return t, nil }
func (t *fakeCovTx) Commit() error                                 { return nil }
func (t *fakeCovTx) Rollback() error                               { return nil }

func (t *fakeCovTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if t.failMatch != "" && strings.Contains(query, t.failMatch) {
		return nil, t.failErr
	}
	if strings.Contains(query, "active_generation_id") {
		return &fakeCovRows{vals: []any{"gen-1"}}, nil
	}
	return &fakeCovRows{vals: []any{int64(1)}}, nil
}

func (t *fakeCovTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	if t.failMatch != "" && strings.Contains(query, t.failMatch) {
		return nil, t.failErr
	}
	if strings.Contains(query, TableSecurityScanningAlertCoverage) {
		t.lastArgs = args
		return affectedResult(t.covUpserts), nil
	}
	return affectedResult(1), nil
}

func TestUpsertScanningAlertsCoverageErrorsAndTableResult(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("db boom")
	baseWrite := ScanningAlertWrite{
		ScopeID: "scope-1", GenerationID: "gen-1",
		Alerts: []ScanningAlert{{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
			Provider: "github", RepositoryID: "repository:r_1", AlertKey: "1", State: "open",
		}},
		Deletions: []ScanningAlertDeletion{{
			Fence: Fence{Token: 1, ObservedAt: testTime},
			ScanningAlertKey: ScanningAlertKey{
				AlertKind: AlertKindCodeScanning, Provider: "github", RepositoryID: "repository:r_1", AlertKey: "2",
			},
		}},
		Coverage: []ScanningAlertCoverage{{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
			Provider: "github", State: CoverageStateComplete, WholeGeneration: true,
		}},
	}
	for _, match := range []string{"DELETE FROM security_scanning_alerts_current", TableSecurityScanningAlertCoverage, "SELECT count(*)"} {
		_, err := NewStore(&fakeCovTx{failMatch: match, failErr: sentinel, covUpserts: 1}).UpsertScanningAlerts(context.Background(), baseWrite)
		if !errors.Is(err, sentinel) {
			t.Fatalf("failMatch %q: err = %v, want wrapped %v", match, err, sentinel)
		}
	}
	withCov, err := NewStore(&fakeCovTx{covUpserts: 1}).UpsertScanningAlerts(context.Background(), baseWrite)
	if err != nil {
		t.Fatalf("withCov: %v", err)
	}
	if _, ok := withCov.Tables[TableSecurityScanningAlertCoverage]; !ok {
		t.Fatalf("expected coverage table entry when Upserted > 0: %+v", withCov.Tables)
	}
	noCov, err := NewStore(&fakeCovTx{covUpserts: 0}).UpsertScanningAlerts(context.Background(), baseWrite)
	if err != nil {
		t.Fatalf("noCov: %v", err)
	}
	if _, ok := noCov.Tables[TableSecurityScanningAlertCoverage]; ok {
		t.Fatalf("unexpected coverage table entry when Upserted == 0: %+v", noCov.Tables)
	}
}

func TestPersistScanningAlertCoverageQuarantineDowngrade(t *testing.T) {
	t.Parallel()
	write := ScanningAlertWrite{ScopeID: "scope-1", GenerationID: "gen-1"}
	for _, tc := range []struct {
		name      string
		cov       ScanningAlertCoverage
		wantState string
		wantQuar  bool
	}{
		{"zero quarantine stays complete", ScanningAlertCoverage{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
			Provider: "github", State: CoverageStateComplete,
		}, CoverageStateComplete, false},
		{"quarantined complete downgrades to incomplete", ScanningAlertCoverage{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
			Provider: "github", State: CoverageStateComplete, QuarantineCount: 1,
		}, CoverageStateIncomplete, true},
		{"quarantined incomplete stays incomplete without adding reason", ScanningAlertCoverage{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning,
			Provider: "github", State: CoverageStateIncomplete, QuarantineCount: 1,
		}, CoverageStateIncomplete, false},
	} {
		tx := &fakeCovTx{covUpserts: 1}
		if _, err := persistScanningAlertCoverage(context.Background(), tx, write, []ScanningAlertCoverage{tc.cov}); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(tx.lastArgs) < 10 {
			t.Fatalf("%s: expected >= 10 upsert args, got %d", tc.name, len(tx.lastArgs))
		}
		if got := fmt.Sprint(tx.lastArgs[5]); !strings.Contains(got, tc.wantState) {
			t.Fatalf("%s: state arg = %q, want %q", tc.name, got, tc.wantState)
		}
		if hasQuar := strings.Contains(fmt.Sprint(tx.lastArgs[9]), "quarantined_facts_present"); hasQuar != tc.wantQuar {
			t.Fatalf("%s: reasons arg = %q, want quarantined_facts_present=%v", tc.name, fmt.Sprint(tx.lastArgs[9]), tc.wantQuar)
		}
	}
}
