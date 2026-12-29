// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
)

// ServiceCatalogCorrelationResolutionNotReadyFailureClass classifies a service
// catalog correlation intent deferred until the relationship corpus fence
// closes.
const ServiceCatalogCorrelationResolutionNotReadyFailureClass = "service_catalog_correlation_resolution_not_ready"

// RuntimeNotReadyFailureClass classifies a service catalog correlation intent
// deferred until correlated repositories' runtime producers settle.
const RuntimeNotReadyFailureClass = "service_catalog_correlation_runtime_not_ready"

// ServiceMaterializationRow is the single-column cursor the supersede query
// returns.
type ServiceMaterializationRow interface {
	Scan(...any) error
}

// ServiceMaterializationTx is the narrow transactional surface the lineage
// writer needs: the supersede + insert + snapshot writes commit atomically
// under one transaction.
type ServiceMaterializationTx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) ServiceMaterializationRow
	Commit() error
	Rollback() error
}

// ServiceDocumentationRecord is one durable documentation fact that references
// a service, as read from the documentation fact read path.
type ServiceDocumentationRecord struct {
	SourceSystem    string
	SourceRecordID  string
	DocumentID      string
	FactKind        string
	SourceURI       string
	ObservationHash string
	SourceACLState  string
	Retired         bool
}

// ServiceIncidentRecord is one durable incident-routing evidence row that
// routes to a service.
type ServiceIncidentRecord struct {
	Provider           string
	ProviderIncidentID string
	Slot               string
	EvidenceKind       string
	EvidenceID         string
	TruthLabel         string
	ProviderObjectID   string
	DeclaredMatchState string
	RedactionState     string
	Retired            bool
}

// ServiceVulnerabilityRecord is one durable advisory-affects-package evidence
// row for a service.
type ServiceVulnerabilityRecord struct {
	CanonicalID       string
	PackageEcosystem  string
	PackageName       string
	PrimaryAdvisoryID string
	Severity          string
	KEVListed         bool
	EPSSScore         string
	SourceConfidence  string
	SourceFreshness   string
	Retired           bool
}
