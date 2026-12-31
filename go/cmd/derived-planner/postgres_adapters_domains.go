// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"database/sql"
	"log/slog"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/ownedpackage"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/retirement"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	derivedpkgreg "github.com/eshu-hq/eshu/go/internal/workflow/planner/packageregistry"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
	derivedsecalert "github.com/eshu-hq/eshu/go/internal/workflow/planner/securityalert"
	derivedtfstate "github.com/eshu-hq/eshu/go/internal/workflow/planner/tfstate"
)

func buildScannerImageAdapters(sqlDB *sql.DB, planner *derivedscanner.Planner) {
	if planner == nil {
		return
	}
	pgDB := postgres.SQLDB{DB: sqlDB}
	planner.Store = pgscanner.NewStore(pgDB, pgDB)
}

func buildPackageRegistryAdapters(sqlDB *sql.DB, planner *derivedpkgreg.Planner) {
	if planner == nil {
		return
	}
	planner.OwnedPackageTargetReader = ownedpackage.NewStore(postgres.SQLDB{DB: sqlDB})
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
	planner.GitReadiness = pgtfstate.TerraformStateGitReadinessChecker{
		DB: statusstore.SQLQueryer{DB: sqlDB},
	}
	planner.BackendFacts = clouddrift.TerraformDriftOverlay{
		DB:          postgres.SQLDB{DB: sqlDB},
		Instruments: instruments,
		Logger:      logger,
		Caller:      pgtfstate.TerraformBackendCallerWorkflowCoordinator,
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
