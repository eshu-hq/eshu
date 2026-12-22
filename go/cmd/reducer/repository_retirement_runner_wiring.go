// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	retirementrunner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// repositoryRetirementRunnerEnabledEnv gates the repository retirement
// runner (#10822 S1). Registered in go/internal/envregistry/entries.go;
// keep the two in lockstep.
const repositoryRetirementRunnerEnabledEnv = "ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED"

// loadRepositoryRetirementRunnerEnabled reads the runner switch (default
// false until the #10822 S5 cutover). A value that does not parse stops
// startup with an error naming the variable.
func loadRepositoryRetirementRunnerEnabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	raw := strings.TrimSpace(getenv(repositoryRetirementRunnerEnabledEnv))
	if raw == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s=%q: want a strconv.ParseBool value (true/false, 1/0, t/f spellings)",
			repositoryRetirementRunnerEnabledEnv, raw)
	}
	return enabled, nil
}

// repositoryRetirementRunnerFor builds the S1 scaffold runner over the
// claim store when the switch is on, and nil (no SQL issued) when it is
// off. The stage list is deliberately empty in S1: claims park back to
// pending after the plan check until the graph and purge stages land.
func repositoryRetirementRunnerFor(
	getenv func(string) string,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	gate retirementrunner.MaintenanceGate,
	logger *slog.Logger,
) (*retirementrunner.Runner, error) {
	enabled, err := loadRepositoryRetirementRunnerEnabled(getenv)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, nil
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "reducer"
	}
	runner := &retirementrunner.Runner{
		Store: pgretirement.NewStore(database),
		Config: retirementrunner.Config{
			LeaseOwner: fmt.Sprintf("repository-retirement-runner:%s:%d", hostname, os.Getpid()),
		},
		Instruments: instruments,
		Logger:      logger,
	}
	if gate != nil {
		runner.Gate = gate
	}
	return runner, nil
}
