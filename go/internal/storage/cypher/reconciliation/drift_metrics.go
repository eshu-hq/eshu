// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

const (
	// StatementMetadataReconciliationDriftKey marks a canonical retract statement
	// whose successful graph delete counters should contribute to reconciliation
	// drift telemetry.
	StatementMetadataReconciliationDriftKey = sourcecypher.StatementMetadataReconciliationDriftKey

	reconciliationDriftDomainCanonicalGraph = "canonical_graph"
	reconciliationDriftKindEdge             = "edge"
	reconciliationDriftKindNode             = "node"
)

// StatementRetractionCounts carries graph driver delete counters for one
// executed statement. Driver adapters accumulate these inside the transaction
// and publish them only after the transaction commits.
type StatementRetractionCounts struct {
	Statement            sourcecypher.Statement
	NodesDeleted         int64
	RelationshipsDeleted int64
}

// RecordReconciliationDriftRetractionCounts records every marked statement in a
// committed write transaction.
func RecordReconciliationDriftRetractionCounts(
	ctx context.Context,
	instruments *telemetry.Instruments,
	counts []StatementRetractionCounts,
) {
	for _, count := range counts {
		RecordReconciliationDriftRetractions(
			ctx,
			instruments,
			count.Statement,
			count.NodesDeleted,
			count.RelationshipsDeleted,
		)
	}
}

// RecordReconciliationDriftRetractions records actual graph delete counters for
// a marked reconciliation retract statement.
func RecordReconciliationDriftRetractions(
	ctx context.Context,
	instruments *telemetry.Instruments,
	statement sourcecypher.Statement,
	nodesDeleted int64,
	relationshipsDeleted int64,
) {
	if instruments == nil || instruments.ReconciliationDriftRetractions == nil {
		return
	}
	if statement.Operation != sourcecypher.OperationCanonicalRetract || statement.Parameters == nil {
		return
	}
	marked, _ := statement.Parameters[StatementMetadataReconciliationDriftKey].(bool)
	if !marked {
		return
	}
	phase, _ := statement.Parameters[sourcecypher.StatementMetadataPhaseKey].(string)
	if phase == "" {
		phase = "unknown"
	}
	recordReconciliationDriftRetraction(ctx, instruments, phase, reconciliationDriftKindNode, nodesDeleted)
	recordReconciliationDriftRetraction(ctx, instruments, phase, reconciliationDriftKindEdge, relationshipsDeleted)
}

func recordReconciliationDriftRetraction(
	ctx context.Context,
	instruments *telemetry.Instruments,
	phase string,
	kind string,
	count int64,
) {
	if count <= 0 {
		return
	}
	instruments.ReconciliationDriftRetractions.Add(ctx, count, metric.WithAttributes(
		telemetry.AttrDomain(reconciliationDriftDomainCanonicalGraph),
		telemetry.AttrWritePhase(phase),
		telemetry.AttrKind(kind),
	))
}

// Write-count capture plumbing (WriteCounters, WriteCountsCollector, and
// the Bolt summary-counter surface) lives in write_counts.go; this file
// keeps only reconciliation-drift OTEL telemetry.
