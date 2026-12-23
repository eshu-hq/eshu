// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement/graphadapter"
	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type execQueryerOnlyDB struct{}

func (execQueryerOnlyDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (execQueryerOnlyDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

// TestRepositoryRetirementRunnerIsOffByDefault pins the #10822 S1 gate:
// without the env switch (or with it false) the reducer builds no runner,
// so the claim store is never constructed against the database and issues
// no SQL (refusingDatabase fails the test on any statement).
func TestRepositoryRetirementRunnerIsOffByDefault(t *testing.T) {
	runner, err := repositoryRetirementRunnerFor(envMap(nil), refusingDatabase{t}, graphadapter.Deps{}, nil, nil, nil)
	if err != nil || runner != nil {
		t.Fatalf("no-env runner = %v, %v; want nil, nil (switch must default off)", runner, err)
	}
	off := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "false"})
	runner, err = repositoryRetirementRunnerFor(off, refusingDatabase{t}, graphadapter.Deps{}, nil, nil, nil)
	if err != nil || runner != nil {
		t.Fatalf("off runner = %v, %v; want nil, nil", runner, err)
	}
}

func TestRepositoryRetirementRunnerBuiltWhenEnabled(t *testing.T) {
	on := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "true"})
	runner, err := repositoryRetirementRunnerFor(on, refusingDatabase{t}, graphadapter.Deps{}, nil, nil, nil)
	if err != nil {
		t.Fatalf("enabled wiring: %v", err)
	}
	if runner == nil || runner.Store == nil || runner.Config.LeaseOwner == "" {
		t.Fatalf("runner = %+v, want a wired store and lease owner", runner)
	}
	if runner.PlanHash != retirementrunner.GraphPlanHash() {
		t.Fatalf("plan hash = %q, want the S3 graph plan hash", runner.PlanHash)
	}
	if len(runner.Stages) != 5 {
		t.Fatalf("stages = %d, want quiesce, barrier, graph retract, census, and purge", len(runner.Stages))
	}
	if _, ok := runner.Stages[0].(*retirementrunner.QuiesceStage); !ok {
		t.Fatalf("stage 0 = %T, want *QuiesceStage", runner.Stages[0])
	}
	if _, ok := runner.Stages[1].(*retirementrunner.BarrierStage); !ok {
		t.Fatalf("stage 1 = %T, want *BarrierStage", runner.Stages[1])
	}
	if _, ok := runner.Stages[2].(*retirementrunner.GraphRetractStage); !ok {
		t.Fatalf("stage 2 = %T, want *GraphRetractStage", runner.Stages[2])
	}
	if _, ok := runner.Stages[3].(*retirementrunner.CensusStage); !ok {
		t.Fatalf("stage 3 = %T, want *CensusStage", runner.Stages[3])
	}
	if _, ok := runner.Stages[4].(*retirementrunner.PurgeStage); !ok {
		t.Fatalf("stage 4 = %T, want *PurgeStage", runner.Stages[4])
	}
}

func TestRepositoryRetirementRunnerRejectsUnparsableSwitch(t *testing.T) {
	bad := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "sometimes"})
	if _, err := repositoryRetirementRunnerFor(bad, refusingDatabase{t}, graphadapter.Deps{}, nil, nil, nil); err == nil {
		t.Fatal("unparsable switch accepted; startup must fail naming the variable")
	}
}

func TestRepositoryRetirementRunnerRequiresBeginnerWhenEnabled(t *testing.T) {
	on := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "true"})
	_, err := repositoryRetirementRunnerFor(on, execQueryerOnlyDB{}, graphadapter.Deps{}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "db.Beginner") {
		t.Fatalf("non-beginner err = %v, want error naming db.Beginner", err)
	}
}
