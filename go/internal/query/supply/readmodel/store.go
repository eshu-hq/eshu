// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// PostgresStore executes bounded, indexed queries over sbom_components_current
// and security_scanning_alerts_current through db.ReadStore.
type PostgresStore struct {
	reader db.ReadStore
}

// NewPostgresStoreWithReadStore constructs a PostgresStore backed by reader.
// Returns nil when reader is nil so handlers fail closed with 503.
func NewPostgresStoreWithReadStore(reader db.ReadStore) *PostgresStore {
	if reader == nil {
		return nil
	}
	return &PostgresStore{reader: reader}
}

// ListSBOMComponents returns up to filter.Limit rows from sbom_components_current.
func (s *PostgresStore) ListSBOMComponents(ctx context.Context, filter SBOMComponentFilter) ([]SBOMComponentRow, error) {
	if s == nil || s.reader == nil {
		return nil, fmt.Errorf("sbom components store is unavailable")
	}
	if filter.Grant.Empty() {
		return []SBOMComponentRow{}, nil
	}
	query, args := BuildListSBOMComponentsQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query sbom_components_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]SBOMComponentRow, 0, max(filter.Limit, 0))
	for rows.Next() {
		var row SBOMComponentRow
		var licenses, repoIDs, workloadIDs array.StringArray
		if err := rows.Scan(
			&row.ScopeID, &row.DocumentID, &row.ComponentKey, &row.FactID, &row.ComponentID,
			&row.PURL, &row.PackageName, &row.Ecosystem, &row.Version, &licenses,
			&row.PackageID, &row.CPE, &row.ComponentType, &row.DependencyScope, &row.SupplierName,
			&row.SubjectDigest, &repoIDs, &workloadIDs, &row.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan sbom_components_current row: %w", err)
		}
		row.Licenses = []string(licenses)
		row.RepositoryIDs, row.WorkloadIDs = filterSBOMTenantIDs(row.ScopeID, []string(repoIDs), []string(workloadIDs), filter.Grant)
		row.ObservedAt = row.ObservedAt.UTC()
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sbom_components_current: %w", err)
	}
	return out, nil
}

// ListCodeScanningAlerts returns up to filter.Limit metadata-only code scanning
// alerts from security_scanning_alerts_current.
func (s *PostgresStore) ListCodeScanningAlerts(ctx context.Context, filter ScanningAlertFilter) ([]CodeScanningAlertRow, error) {
	if s == nil || s.reader == nil {
		return nil, fmt.Errorf("code scanning alerts store is unavailable")
	}
	if filter.Grant.Empty() {
		return []CodeScanningAlertRow{}, nil
	}
	filter.Match.AlertKind = AlertKindCodeScanning
	query, args := BuildListScanningAlertsQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query code scanning alerts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]CodeScanningAlertRow, 0, max(filter.Limit, 0))
	for rows.Next() {
		var row CodeScanningAlertRow
		var cwes array.StringArray
		var alertNum, startLine, endLine sql.NullInt64
		var createdAt, updatedAt, closedAt sql.NullTime
		if err := rows.Scan(
			&row.ScopeID, &row.Provider, &row.RepositoryID, &row.RepositoryName, &row.AlertKey,
			&row.FactID, &row.ProviderRepositoryID, &row.ProviderAlertID, &alertNum,
			&row.State, &row.Severity, &row.RuleID, &row.RuleName, &row.RuleSeverity,
			&cwes, &row.ToolName, &row.ToolVersion, &row.Category, &row.DismissedReason,
			&row.FilePath, &startLine, &endLine, &row.CommitSHA, &row.Ref,
			&row.SourceURL, &createdAt, &updatedAt, &closedAt, &row.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan code scanning alert row: %w", err)
		}
		row.CWEs = []string(cwes)
		row.ProviderAlertNumber = nullIntPtr(alertNum)
		row.StartLine = nullIntPtr(startLine)
		row.EndLine = nullIntPtr(endLine)
		row.ProviderCreatedAt = nullTimePtr(createdAt)
		row.ProviderUpdatedAt = nullTimePtr(updatedAt)
		row.ClosedAt = nullTimePtr(closedAt)
		row.ObservedAt = row.ObservedAt.UTC()
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate code scanning alerts: %w", err)
	}
	return out, nil
}

// ListSecretScanningAlerts returns up to filter.Limit strictly metadata-only
// secret scanning alerts from security_scanning_alerts_current.
func (s *PostgresStore) ListSecretScanningAlerts(ctx context.Context, filter ScanningAlertFilter) ([]SecretScanningAlertRow, error) {
	if s == nil || s.reader == nil {
		return nil, fmt.Errorf("secret scanning alerts store is unavailable")
	}
	if filter.Grant.Empty() {
		return []SecretScanningAlertRow{}, nil
	}
	filter.Match.AlertKind = AlertKindSecretScanning
	query, args := BuildListScanningAlertsQuery(filter)
	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query secret scanning alerts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]SecretScanningAlertRow, 0, max(filter.Limit, 0))
	for rows.Next() {
		var row SecretScanningAlertRow
		var alertNum, startLine, endLine sql.NullInt64
		var pushBypass, pubLeaked, multiRepo sql.NullBool
		var createdAt, updatedAt, closedAt sql.NullTime
		if err := rows.Scan(
			&row.ScopeID, &row.Provider, &row.RepositoryID, &row.RepositoryName, &row.AlertKey,
			&row.FactID, &row.ProviderRepositoryID, &row.ProviderAlertID, &alertNum,
			&row.State, &row.SecretType, &row.SecretTypeDisplayName, &row.Validity, &row.Resolution,
			&pushBypass, &pubLeaked, &multiRepo, &row.LocationType,
			&row.FilePath, &startLine, &endLine, &row.CommitSHA, &row.Ref,
			&row.SourceURL, &createdAt, &updatedAt, &closedAt, &row.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan secret scanning alert row: %w", err)
		}
		row.ProviderAlertNumber = nullIntPtr(alertNum)
		row.PushProtectionBypassed = nullBoolPtr(pushBypass)
		row.PubliclyLeaked = nullBoolPtr(pubLeaked)
		row.MultiRepo = nullBoolPtr(multiRepo)
		row.StartLine = nullIntPtr(startLine)
		row.EndLine = nullIntPtr(endLine)
		row.ProviderCreatedAt = nullTimePtr(createdAt)
		row.ProviderUpdatedAt = nullTimePtr(updatedAt)
		row.ClosedAt = nullTimePtr(closedAt)
		row.ObservedAt = row.ObservedAt.UTC()
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate secret scanning alerts: %w", err)
	}
	return out, nil
}

func nullIntPtr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	out := v.Int64
	return &out
}

func nullBoolPtr(v sql.NullBool) *bool {
	if !v.Valid {
		return nil
	}
	out := v.Bool
	return &out
}

func nullTimePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	out := v.Time.UTC()
	return &out
}

// filterSBOMTenantIDs intersects a shared sbom_components_current row's
// repository_ids and workload_ids with a scoped caller's grants so tenant A
// never observes tenant B's repository or workload IDs on a shared component
// row. When any owning repository on the row is outside the caller's grants,
// workload_ids (which carry no per-repository ownership column in this table)
// are omitted fail-closed.
func filterSBOMTenantIDs(scopeID string, repoIDs, workloadIDs []string, grant Grant) ([]string, []string) {
	if grant.AllScopes {
		return repoIDs, workloadIDs
	}
	scopeGranted := slices.Contains(grant.AllowedScopeIDs, scopeID)
	if len(grant.AllowedRepositoryIDs) == 0 {
		if !scopeGranted {
			return nil, nil
		}
		return repoIDs, workloadIDs
	}
	allowedRepos := make([]string, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		if slices.Contains(grant.AllowedRepositoryIDs, repoID) || slices.Contains(grant.AllowedScopeIDs, repoID) {
			allowedRepos = append(allowedRepos, repoID)
		}
	}
	if scopeGranted && len(allowedRepos) == 0 {
		// Row was authorized solely through a separate scope grant whose
		// repositories are not enumerated in AllowedRepositoryIDs.
		return repoIDs, workloadIDs
	}
	if len(allowedRepos) == 0 {
		return nil, nil
	}
	if len(allowedRepos) < len(repoIDs) {
		// Shared cross-tenant row: strip unverified workload_ids fail-closed.
		return allowedRepos, nil
	}
	return allowedRepos, workloadIDs
}
