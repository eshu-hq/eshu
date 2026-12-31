// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	clouddrift "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	incidentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/incident"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// ClaimLeaseDuration is the lease the reducer work queue grants a claimed
	// item. The service heartbeats a running item every half of it, and the
	// identity epoch cache bounds how long one waiter may block on other
	// callers' flights to that same heartbeat interval (#7805).
	ClaimLeaseDuration = time.Minute

	// WorkQueueLeaseOwner is the lease owner of the reducer work queue. The
	// supply_chain_impact holder fan-out and CI/CD completion gate fence their
	// own-item updates on the same value the queue fences an acknowledgement on.
	WorkQueueLeaseOwner = "reducer"

	driftPriorConfigDepthEnv         = "ESHU_DRIFT_PRIOR_CONFIG_DEPTH"
	awsDriftEvidenceCacheMaxBytesEnv = "ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES"
)

// AWSDriftEvidenceCacheMaxBytes reads ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES.
// Empty, zero, negative, or non-integer input returns the evidence-based
// default (awscloud.DefaultAWSDriftEvidenceCacheMaxBytes) with a WARN log so
// a typo cannot disable sharing or blow the budget.
func AWSDriftEvidenceCacheMaxBytes(getenv func(string) string, logger *slog.Logger) int64 {
	raw := strings.TrimSpace(getenv(awsDriftEvidenceCacheMaxBytesEnv))
	if raw == "" {
		return cloud.DefaultAWSDriftEvidenceCacheMaxBytes
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		if logger != nil {
			logger.LogAttrs(
				context.Background(), slog.LevelWarn,
				"invalid ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES; falling back to default",
				slog.String("raw", raw),
				slog.String(telemetry.LogKeyFailureClass, "env_parse"),
			)
		}
		return cloud.DefaultAWSDriftEvidenceCacheMaxBytes
	}
	return n
}

// ParsePriorConfigDepth converts the ESHU_DRIFT_PRIOR_CONFIG_DEPTH env value
// into the loader's bound. Empty input and explicit "0" both return 0.
// Negative or non-integer values emit a WARN log and fall back to 0.
func ParsePriorConfigDepth(raw string, logger *slog.Logger) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		if logger != nil {
			logger.LogAttrs(
				context.Background(), slog.LevelWarn,
				"invalid ESHU_DRIFT_PRIOR_CONFIG_DEPTH; falling back to default",
				slog.String("raw", raw),
				slog.String(telemetry.LogKeyFailureClass, "env_parse"),
			)
		}
		return 0
	}
	return n
}

// incidentRepositoryCorrelationWiring builds the production adapters for the
// durable incident -> repository correlation domain (#2161).
func incidentRepositoryCorrelationWiring(database db.ExecQueryer, instruments *telemetry.Instruments) (
	incident.AppliedPagerDutyServiceRoutingLoader,
	incident.BackendRepositoryResolver,
	incident.IncidentRepositoryCorrelationWriter,
) {
	driftOverlay := clouddrift.TerraformDriftOverlay{
		DB:          database,
		Instruments: instruments,
		Caller:      pgtfstate.TerraformBackendCallerReducer,
	}
	loader := incidentstore.PostgresAppliedPagerDutyServiceRoutingLoader{DB: database}
	resolver := incidentstore.BackendRepositoryResolverAdapter{
		Resolver: tfstatebackend.NewResolver(driftOverlay),
	}
	writer := incident.PostgresIncidentRepositoryCorrelationWriter{DB: database}
	return loader, resolver, writer
}

func loadBoolOrDefault(getenv func(string) string, key string, defaultValue bool) bool {
	if getenv == nil {
		return defaultValue
	}
	raw := strings.TrimSpace(strings.ToLower(getenv(key)))
	switch raw {
	case "":
		return defaultValue
	case "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	default:
		return defaultValue
	}
}
