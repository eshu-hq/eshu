// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ManifestDependencyQueryExecMode pins the pgx exec mode of every page of
// ListActivePackageManifestDependencyFacts so PostgreSQL plans each execution
// with bound values instead of switching to a generic linear-filter plan after
// five executions.
const ManifestDependencyQueryExecMode = pgx.QueryExecModeCacheDescribe

// Closed read label values of the eshu_dp_package_manifest_dependency_read_*
// histograms identifying which manifest dependency query text ran.
const (
	// ManifestDependencyReadPlain labels the non-Maven pair-probe query text.
	ManifestDependencyReadPlain = "plain"
	// ManifestDependencyReadMavenFamily labels the Maven-family query text with sbt support.
	ManifestDependencyReadMavenFamily = "maven_family"
	// ManifestDependencyReadRepository labels the repository-scoped query text.
	ManifestDependencyReadRepository = "repository"
	// ManifestDependencyReadUnclassified labels any query text absent from ManifestDependencyReadLabels.
	ManifestDependencyReadUnclassified = "unclassified"
)

// ManifestDependencyReadLabels maps each shipped manifest-dependency query
// text to its closed telemetry read label.
var ManifestDependencyReadLabels = map[string]string{
	ListActivePackageManifestDependencyFactsQuery:        ManifestDependencyReadPlain,
	ListActivePackageManifestDependencyFactsWithSBTQuery: ManifestDependencyReadMavenFamily,
	ListActiveRepositoryManifestDependencyFactsQuery:     ManifestDependencyReadRepository,
}

// ManifestDependencyReadLabel returns the closed read label for query, or
// ManifestDependencyReadUnclassified if query is not registered.
func ManifestDependencyReadLabel(query string) string {
	if read, ok := ManifestDependencyReadLabels[query]; ok {
		return read
	}
	return ManifestDependencyReadUnclassified
}

// RecordManifestDependencyRead records wall time and keyset page count for one
// completed manifest dependency read, labeled by query's read label.
func RecordManifestDependencyRead(ctx context.Context, instruments *telemetry.Instruments, query string, started time.Time, rows int) {
	if instruments == nil {
		return
	}
	attrs := metric.WithAttributes(telemetry.AttrRead(ManifestDependencyReadLabel(query)))
	if instruments.PackageManifestDependencyReadDuration != nil {
		instruments.PackageManifestDependencyReadDuration.Record(ctx, time.Since(started).Seconds(), attrs)
	}
	if instruments.PackageManifestDependencyReadPages != nil {
		instruments.PackageManifestDependencyReadPages.Record(ctx, int64(rows/pgshared.ListFactsByKindPageSize+1), attrs)
	}
}

// ManifestDeltaOverlayScopeParam is the placeholder where the package manifest
// reader's derived base pages bind candidate base generation IDs ($1-$5 are
// package managers, names, keyset cursor, and page size).
const ManifestDeltaOverlayScopeParam = 6

// RepositoryManifestDeltaOverlayScopeParam is the placeholder where the
// repository-scoped manifest reader's derived base pages bind candidate base
// generation IDs ($1-$5 are scope, keyset cursor, fetch bound, and dev flag).
const RepositoryManifestDeltaOverlayScopeParam = 6

// ManifestDeltaOverlayTelemetry builds the Telemetry sink for manifest
// dependency delta-overlay reads under the given closed read label.
func ManifestDeltaOverlayTelemetry(instruments *telemetry.Instruments, read string) Telemetry {
	sink := Telemetry{
		Read:      read,
		Subject:   "manifest dependency read",
		SpanEvent: "package_manifest_dependency_read.delta_union",
	}
	if instruments != nil {
		sink.Counter = instruments.PackageManifestDependencyReadDeltaUnion
	}
	return sink
}
