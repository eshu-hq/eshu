// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"database/sql"
	"log/slog"

	"go.opentelemetry.io/otel/trace"

	derivedpkgreg "github.com/eshu-hq/eshu/go/internal/derivedplanner/packageregistry"
	derivedsecalert "github.com/eshu-hq/eshu/go/internal/derivedplanner/securityalert"
	derivedtfstate "github.com/eshu-hq/eshu/go/internal/derivedplanner/tfstate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/retirement"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func buildPackageRegistryAdapters(sqlDB *sql.DB, planner *derivedpkgreg.Planner) {
	if planner == nil {
		return
	}
	planner.OwnedPackageTargetReader = postgres.NewFactStore(postgres.SQLDB{DB: sqlDB})
}

func buildTerraformStateAdapters(
	sqlDB *sql.DB,
	planner *derivedtfstate.Planner,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) {
	if planner == nil {
		return
	}
	planner.GitReadiness = postgres.TerraformStateGitReadinessChecker{
		DB: postgres.SQLQueryer{DB: sqlDB},
	}
	planner.BackendFacts = postgres.TerraformDriftOverlay{
		Store:  postgres.NewFactStore(postgres.SQLDB{DB: sqlDB}).WithInstruments(instruments).WithLogger(logger),
		Caller: postgres.TerraformBackendCallerWorkflowCoordinator,
	}
}

func buildSecurityAlertAdapters(
	sqlDB *sql.DB,
	planner *derivedsecalert.Planner,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) {
	if planner == nil {
		return
	}
	shardScopesDB := &postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: sqlDB},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "security_alert_shard_scopes",
	}
	planner.WorkPlanner.ShardScopes = retirement.NewReader(shardScopesDB)
	planner.WorkPlanner.Logger = logger
}
