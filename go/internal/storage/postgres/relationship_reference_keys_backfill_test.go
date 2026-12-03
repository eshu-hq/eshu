// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
)

func TestRunSecurityAlertReconciliationKeyBackfillPass_AlreadyReadyIdlesWithoutRescan(t *testing.T) {
	t.Parallel()

	runCalled := false
	censusCalled := false
	cleanCalled := false
	markCalled := false

	report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), securityAlertReconciliationKeyBackfillSteps{
		isReady: func(context.Context) (bool, error) { return true, nil },
		runBackfill: func(context.Context, int, int) (bool, error) {
			runCalled = true
			return true, nil
		},
		orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			censusCalled = true
			return nil, nil
		},
		cleanOrphans: func(context.Context, string, string) (int64, error) {
			cleanCalled = true
			return 0, nil
		},
		markReady: func(context.Context) error {
			markCalled = true
			return nil
		},
	}, 25, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Ready || !report.AlreadyReady || !report.Completed || report.MarkedReady {
		t.Fatalf("report = %+v, want Ready=true AlreadyReady=true Completed=true MarkedReady=false", report)
	}
	if runCalled || censusCalled || cleanCalled || markCalled {
		t.Fatalf("unexpected side effects when already ready: run=%v census=%v clean=%v mark=%v", runCalled, censusCalled, cleanCalled, markCalled)
	}
}

func TestRunSecurityAlertReconciliationKeyBackfillPass_IncompleteDoesNotCheckOrphansOrMarkReady(t *testing.T) {
	t.Parallel()

	var gotScopes, gotPage int
	censusCalled := false
	cleanCalled := false
	markCalled := false

	report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), securityAlertReconciliationKeyBackfillSteps{
		isReady: func(context.Context) (bool, error) { return false, nil },
		runBackfill: func(_ context.Context, scopes, page int) (bool, error) {
			gotScopes, gotPage = scopes, page
			return false, nil
		},
		orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			censusCalled = true
			return nil, nil
		},
		cleanOrphans: func(context.Context, string, string) (int64, error) {
			cleanCalled = true
			return 0, nil
		},
		markReady: func(context.Context) error {
			markCalled = true
			return nil
		},
	}, 10, 250)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotScopes != 10 || gotPage != 250 {
		t.Fatalf("runBackfill args = (%d, %d), want (10, 250)", gotScopes, gotPage)
	}
	if report.Ready || report.Completed || report.MarkedReady {
		t.Fatalf("report = %+v, want Ready=false Completed=false MarkedReady=false", report)
	}
	if censusCalled || cleanCalled || markCalled {
		t.Fatalf("unexpected post-completion calls: census=%v clean=%v mark=%v", censusCalled, cleanCalled, markCalled)
	}
}

func TestRunSecurityAlertReconciliationKeyBackfillPass_CompletedWithZeroOrphansMarksReady(t *testing.T) {
	t.Parallel()

	censusCalls := 0
	cleanCalls := 0
	markCalls := 0

	report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), securityAlertReconciliationKeyBackfillSteps{
		isReady:     func(context.Context) (bool, error) { return false, nil },
		runBackfill: func(context.Context, int, int) (bool, error) { return true, nil },
		orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			censusCalls++
			return nil, nil
		},
		cleanOrphans: func(context.Context, string, string) (int64, error) {
			cleanCalls++
			return 0, nil
		},
		markReady: func(context.Context) error {
			markCalls++
			return nil
		},
	}, 25, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Ready || !report.Completed || !report.MarkedReady || report.AlreadyReady {
		t.Fatalf("report = %+v, want Ready=true Completed=true MarkedReady=true AlreadyReady=false", report)
	}
	if censusCalls != 1 || cleanCalls != 0 || markCalls != 1 {
		t.Fatalf("calls = census:%d clean:%d mark:%d, want 1/0/1", censusCalls, cleanCalls, markCalls)
	}
}

func TestRunSecurityAlertReconciliationKeyBackfillPass_CleansOrphansAndMarksReadyWhenZeroRemain(t *testing.T) {
	t.Parallel()

	censusCalls := 0
	var cleaned []string
	markCalls := 0

	report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), securityAlertReconciliationKeyBackfillSteps{
		isReady:     func(context.Context) (bool, error) { return false, nil },
		runBackfill: func(context.Context, int, int) (bool, error) { return true, nil },
		orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			censusCalls++
			if censusCalls == 1 {
				return []SecurityAlertReconciliationKeyOrphanGeneration{
					{ScopeID: "scope-a", GenerationID: "gen-1", OrphanRows: 3},
					{ScopeID: "scope-b", GenerationID: "gen-2", OrphanRows: 2},
				}, nil
			}
			return nil, nil
		},
		cleanOrphans: func(_ context.Context, scopeID, generationID string) (int64, error) {
			cleaned = append(cleaned, scopeID+"/"+generationID)
			if scopeID == "scope-a" {
				return 3, nil
			}
			return 2, nil
		},
		markReady: func(context.Context) error {
			markCalls++
			return nil
		},
	}, 25, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !report.Ready || !report.Completed || !report.MarkedReady {
		t.Fatalf("report = %+v, want Ready=true Completed=true MarkedReady=true", report)
	}
	if report.OrphansFound != 5 || report.OrphansDeleted != 5 || report.OrphansRemaining != 0 {
		t.Fatalf("orphan counts = found:%d deleted:%d remaining:%d, want 5/5/0",
			report.OrphansFound, report.OrphansDeleted, report.OrphansRemaining)
	}
	if censusCalls != 2 || markCalls != 1 || len(cleaned) != 2 || cleaned[0] != "scope-a/gen-1" || cleaned[1] != "scope-b/gen-2" {
		t.Fatalf("calls = census:%d mark:%d cleaned:%v", censusCalls, markCalls, cleaned)
	}
}

func TestRunSecurityAlertReconciliationKeyBackfillPass_DoesNotMarkReadyWhenOrphansPersist(t *testing.T) {
	t.Parallel()

	censusCalls := 0
	markCalls := 0

	report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), securityAlertReconciliationKeyBackfillSteps{
		isReady:     func(context.Context) (bool, error) { return false, nil },
		runBackfill: func(context.Context, int, int) (bool, error) { return true, nil },
		orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
			censusCalls++
			if censusCalls == 1 {
				return []SecurityAlertReconciliationKeyOrphanGeneration{
					{ScopeID: "scope-a", GenerationID: "gen-1", OrphanRows: 4},
				}, nil
			}
			return []SecurityAlertReconciliationKeyOrphanGeneration{
				{ScopeID: "scope-a", GenerationID: "gen-2", OrphanRows: 1},
			}, nil
		},
		cleanOrphans: func(context.Context, string, string) (int64, error) { return 4, nil },
		markReady: func(context.Context) error {
			markCalls++
			return nil
		},
	}, 25, 500)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if report.Ready || report.MarkedReady || !report.Completed {
		t.Fatalf("report = %+v, want Ready=false MarkedReady=false Completed=true", report)
	}
	if report.OrphansFound != 4 || report.OrphansDeleted != 4 || report.OrphansRemaining != 1 {
		t.Fatalf("orphan counts = found:%d deleted:%d remaining:%d, want 4/4/1",
			report.OrphansFound, report.OrphansDeleted, report.OrphansRemaining)
	}
	if censusCalls != 2 || markCalls != 0 {
		t.Fatalf("calls = census:%d mark:%d, want 2/0", censusCalls, markCalls)
	}
}

func TestRunSecurityAlertReconciliationKeyBackfillPass_ErrorsNeverMarkReady(t *testing.T) {
	t.Parallel()

	boom := errors.New("boom")
	for _, tc := range []struct {
		name  string
		steps securityAlertReconciliationKeyBackfillSteps
	}{
		{
			name: "isReady error",
			steps: securityAlertReconciliationKeyBackfillSteps{
				isReady: func(context.Context) (bool, error) { return false, boom },
			},
		},
		{
			name: "runBackfill error",
			steps: securityAlertReconciliationKeyBackfillSteps{
				isReady:     func(context.Context) (bool, error) { return false, nil },
				runBackfill: func(context.Context, int, int) (bool, error) { return false, boom },
			},
		},
		{
			name: "initial orphan census error",
			steps: securityAlertReconciliationKeyBackfillSteps{
				isReady:      func(context.Context) (bool, error) { return false, nil },
				runBackfill:  func(context.Context, int, int) (bool, error) { return true, nil },
				orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) { return nil, boom },
			},
		},
		{
			name: "clean orphans error",
			steps: securityAlertReconciliationKeyBackfillSteps{
				isReady:     func(context.Context) (bool, error) { return false, nil },
				runBackfill: func(context.Context, int, int) (bool, error) { return true, nil },
				orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
					return []SecurityAlertReconciliationKeyOrphanGeneration{{ScopeID: "s", GenerationID: "g", OrphanRows: 1}}, nil
				},
				cleanOrphans: func(context.Context, string, string) (int64, error) { return 0, boom },
			},
		},
		{
			name: "mark ready error",
			steps: securityAlertReconciliationKeyBackfillSteps{
				isReady:      func(context.Context) (bool, error) { return false, nil },
				runBackfill:  func(context.Context, int, int) (bool, error) { return true, nil },
				orphanCensus: func(context.Context) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) { return nil, nil },
				markReady:    func(context.Context) error { return boom },
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			markCalled := false
			steps := tc.steps
			if steps.markReady == nil {
				steps.markReady = func(context.Context) error {
					markCalled = true
					return nil
				}
			}
			report, err := runSecurityAlertReconciliationKeyBackfillPass(context.Background(), steps, 25, 500)
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want %v", err, boom)
			}
			if report.Ready || report.MarkedReady {
				t.Fatalf("report = %+v, want Ready=false MarkedReady=false on error", report)
			}
			if markCalled {
				t.Fatal("markReady must not be called when an earlier step fails")
			}
		})
	}
}

func TestSecurityAlertReconciliationKeyOrphanSQLMatchesFactKeysAntiJoin(t *testing.T) {
	t.Parallel()

	const antiJoin = "WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id"
	for name, sqlText := range map[string]string{
		"factkeys.OrphanCensusSQL":                      factkeys.OrphanCensusSQL,
		"factkeys.OrphanCleanupSQL":                     factkeys.OrphanCleanupSQL,
		"securityAlertReconciliationKeyOrphanCensusSQL": securityAlertReconciliationKeyOrphanCensusSQL,
		"cleanSecurityAlertReconciliationKeyOrphansSQL": cleanSecurityAlertReconciliationKeyOrphansSQL,
	} {
		if !strings.Contains(sqlText, antiJoin) {
			t.Errorf("%s missing canonical triple anti-join %q", name, antiJoin)
		}
		if !strings.Contains(sqlText, factkeys.SecurityAlertReconciliationTable) {
			t.Errorf("%s missing table %q", name, factkeys.SecurityAlertReconciliationTable)
		}
	}
}

func TestSelectMissingSecurityAlertFactIDsSQLMatchesPartialIndexesAndExcludesContentKinds(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"fact.fact_kind = 'security_alert.repository_alert'",
		"'reducer_package_ownership_correlation'",
		"'reducer_package_consumption_correlation'",
		"'reducer_package_publication_correlation'",
		"fact.fact_kind = 'reducer_package_consumption_correlation'",
		"fact.is_tombstone = FALSE",
		"UNION ALL",
		"ORDER BY candidate.fact_id ASC",
		"LIMIT $2",
	} {
		if !strings.Contains(selectMissingSecurityAlertFactIDsSQL, want) {
			t.Errorf("selectMissingSecurityAlertFactIDsSQL missing %q", want)
		}
	}
	for _, forbidden := range []string{"'content'", "'file'", "'gcp_cloud_relationship'", "relationship_reference_candidate_keys"} {
		if strings.Contains(selectMissingSecurityAlertFactIDsSQL, forbidden) {
			t.Errorf("selectMissingSecurityAlertFactIDsSQL must not reference %s", forbidden)
		}
	}
}
