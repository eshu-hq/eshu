// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// coverageRow is one scripted (scope_id, reason, message, observed_at) row.
type coverageRow struct {
	scopeID, reason, message string
	observedAt               sql.NullTime
}

type scriptedCoverageReader struct {
	rejectingCICDReader
	rows []coverageRow
}

func (r *scriptedCoverageReader) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	r.calls++
	return &scriptedCoverageRows{rows: r.rows, index: -1}, nil
}

type scriptedCoverageRows struct {
	rows  []coverageRow
	index int
}

func (r *scriptedCoverageRows) Next() bool { r.index++; return r.index < len(r.rows) }
func (r *scriptedCoverageRows) Err() error { return nil }
func (r *scriptedCoverageRows) Close() error {
	return nil
}

func (r *scriptedCoverageRows) Scan(dest ...any) error {
	row := r.rows[r.index]
	*dest[0].(*string) = row.scopeID
	*dest[1].(*string) = row.reason
	*dest[2].(*string) = row.message
	*dest[3].(*sql.NullTime) = row.observedAt
	return nil
}

// TestPostgresDeploymentCoverageScansRunScopesAndWarnings proves the row
// contract: any returned row means the anchor has workflow runs, and only rows
// that carry a warning reason become warnings.
func TestPostgresDeploymentCoverageScansRunScopesAndWarnings(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 12, 17, 23, 0, 0, 0, time.FixedZone("EST", -5*3600))
	reader := &scriptedCoverageReader{rows: []coverageRow{
		{scopeID: "scope-1", reason: "deployment_permission_denied", message: "deployments read returned 403 Forbidden", observedAt: sql.NullTime{Time: observed, Valid: true}},
		{scopeID: "scope-2"},
	}}
	coverage, err := NewPostgresReadModelStoreWithReadStore(reader).DeploymentCoverage(t.Context(), DeploymentCoverageFilter{
		RepositoryID: "repository:r_1", Grant: ReadModelGrant{AllScopes: true},
	})
	if err != nil {
		t.Fatalf("DeploymentCoverage() error = %v", err)
	}
	if !coverage.WorkflowRunsObserved {
		t.Fatal("WorkflowRunsObserved = false, want true when run scopes are returned")
	}
	if len(coverage.Warnings) != 1 || coverage.Warnings[0].ScopeID != "scope-1" ||
		coverage.Warnings[0].Reason != "deployment_permission_denied" || !coverage.Warnings[0].ObservedAt.Equal(observed) ||
		coverage.Warnings[0].ObservedAt.Location() != time.UTC {
		t.Fatalf("warnings = %+v, want one UTC deployment_permission_denied warning on scope-1", coverage.Warnings)
	}

	empty, err := NewPostgresReadModelStoreWithReadStore(&scriptedCoverageReader{}).DeploymentCoverage(t.Context(), DeploymentCoverageFilter{
		ScopeID: "scope-9", Grant: ReadModelGrant{AllScopes: true},
	})
	if err != nil || empty.WorkflowRunsObserved || empty.Warnings == nil || len(empty.Warnings) != 0 {
		t.Fatalf("empty coverage = %+v err=%v, want no runs and an explicit empty warning list", empty, err)
	}
}

// TestPostgresDeploymentCoverageRefusesUnboundedOrUngrantedReads proves the
// store never scans every run (no anchor) and never reads for an empty grant,
// and that a backend failure stays wrapped for retry classification.
func TestPostgresDeploymentCoverageRefusesUnboundedOrUngrantedReads(t *testing.T) {
	t.Parallel()

	reader := &scriptedCoverageReader{}
	store := NewPostgresReadModelStoreWithReadStore(reader)
	if _, err := store.DeploymentCoverage(t.Context(), DeploymentCoverageFilter{Grant: ReadModelGrant{AllScopes: true}}); !errors.Is(err, errDeploymentCoverageUnanchored) {
		t.Fatalf("unanchored error = %v, want errDeploymentCoverageUnanchored", err)
	}
	if _, err := store.DeploymentCoverage(t.Context(), DeploymentCoverageFilter{RepositoryID: "repository:r_1"}); err != nil {
		t.Fatalf("empty grant error = %v, want nil", err)
	}
	if reader.calls != 0 {
		t.Fatalf("queries = %d, want 0 for unanchored and empty-grant filters", reader.calls)
	}

	want := errors.New("reader is stale")
	_, err := NewPostgresReadModelStoreWithReadStore(&rejectingCICDReader{err: want}).DeploymentCoverage(t.Context(), DeploymentCoverageFilter{
		RepositoryID: "repository:r_1", Grant: ReadModelGrant{AllScopes: true},
	})
	if !errors.Is(err, want) {
		t.Fatalf("query error = %v, want wrapped %v", err, want)
	}
}

// TestDeploymentCoverageSQLPrunesTheWarningPartition keeps the SQL literal
// domain_family in lockstep with the registry so partition pruning never
// silently prunes the partition that holds ci.warning facts.
func TestDeploymentCoverageSQLPrunesTheWarningPartition(t *testing.T) {
	t.Parallel()

	family, err := facts.DomainFamilyForFactKind(facts.CICDWarningFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(ci.warning) error = %v", err)
	}
	if family != "kubernetes_runtime" {
		t.Fatalf("ci.warning domain family = %q; update BuildDeploymentCoverageQuery's domain_family literal", family)
	}
}
