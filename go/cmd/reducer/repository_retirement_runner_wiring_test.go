// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
)

// TestRepositoryRetirementRunnerIsOffByDefault pins the #10822 S1 gate:
// without the env switch (or with it false) the reducer builds no runner,
// so the claim store is never constructed against the database and issues
// no SQL (refusingDatabase fails the test on any statement).
func TestRepositoryRetirementRunnerIsOffByDefault(t *testing.T) {
	runner, err := repositoryRetirementRunnerFor(envMap(nil), refusingDatabase{t}, nil, nil, nil)
	if err != nil || runner != nil {
		t.Fatalf("no-env runner = %v, %v; want nil, nil (switch must default off)", runner, err)
	}
	off := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "false"})
	runner, err = repositoryRetirementRunnerFor(off, refusingDatabase{t}, nil, nil, nil)
	if err != nil || runner != nil {
		t.Fatalf("off runner = %v, %v; want nil, nil", runner, err)
	}
}

func TestRepositoryRetirementRunnerBuiltWhenEnabled(t *testing.T) {
	on := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "true"})
	runner, err := repositoryRetirementRunnerFor(on, refusingDatabase{t}, nil, nil, nil)
	if err != nil {
		t.Fatalf("enabled wiring: %v", err)
	}
	if runner == nil || runner.Store == nil || runner.Config.LeaseOwner == "" {
		t.Fatalf("runner = %+v, want a wired store and lease owner", runner)
	}
	if len(runner.Stages) != 0 {
		t.Fatalf("stages = %d, want 0 in the S1 scaffold", len(runner.Stages))
	}
}

func TestRepositoryRetirementRunnerRejectsUnparsableSwitch(t *testing.T) {
	bad := envMap(map[string]string{repositoryRetirementRunnerEnabledEnv: "sometimes"})
	if _, err := repositoryRetirementRunnerFor(bad, refusingDatabase{t}, nil, nil, nil); err == nil {
		t.Fatal("unparsable switch accepted; startup must fail naming the variable")
	}
}
