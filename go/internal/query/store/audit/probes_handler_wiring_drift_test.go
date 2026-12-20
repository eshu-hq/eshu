// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/query/terraform/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the CloudRuntimeDriftHandler,
// TerraformConfigStateDriftHandler, and ObservabilityCoverageHandler literals
// in serve_router.go. Every Postgres port reads through the probe's SQL
// recorder.

func wiredCloudRuntimeDriftHandler(reader db.ReadStore) *query.CloudRuntimeDriftHandler {
	return &query.CloudRuntimeDriftHandler{
		Store: query.NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(reader),
	}
}

func wiredTerraformDriftHandler(reader db.ReadStore) *query.TerraformConfigStateDriftHandler {
	return &query.TerraformConfigStateDriftHandler{
		Store: drift.NewPostgresFindingStoreWithReadStore(reader),
	}
}

func wiredObservabilityCoverageHandler(reader db.ReadStore) *query.ObservabilityCoverageHandler {
	return &query.ObservabilityCoverageHandler{
		Content:      query.NewContentReaderWithReadStore(reader),
		Correlations: coverage.NewPostgresCorrelationStoreWithReadStore(reader),
	}
}
