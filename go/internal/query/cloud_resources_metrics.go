// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const cloudResourceSummaryMaxOffset = 10000

func parseCloudResourceSummaryOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(QueryParam(r, "offset"))
	if raw == "" {
		return 0, true
	}
	offset, err := strconv.Atoi(raw)
	if err != nil || offset < 0 || offset > cloudResourceSummaryMaxOffset {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("offset must be between 0 and %d", cloudResourceSummaryMaxOffset))
		return 0, false
	}
	return offset, true
}

// cloudResourceListMeterName scopes the lazily registered cloud-resource list
// instruments to this package. It mirrors the queryHandlerTracer name so traces
// and metrics for the same handler share an instrumentation scope.
const cloudResourceListMeterName = "eshu/go/internal/query"

// cloudResourceListInstruments holds the duration histogram and error counter
// for GET /api/v0/cloud/resources. The instrument names match the canonical
// definitions in go/internal/telemetry/instruments.go; the query package
// records to them through the global meter provider that cmd/api installs via
// telemetry.NewProviders, the same way queryHandlerTracer pulls the global
// tracer provider.
type cloudResourceListInstruments struct {
	duration    metric.Float64Histogram
	errors      metric.Int64Counter
	rowsScanned metric.Int64Histogram
	pageSize    metric.Int64Histogram
	truncations metric.Int64Counter
}

var (
	cloudResourceListInstrumentsOnce sync.Once
	cloudResourceListInstrumentsVal  *cloudResourceListInstruments
)

// cloudResourceListMetrics returns the process-wide cloud-resource list
// instruments, registering them once against the global meter. When
// registration fails (for example before a meter provider is installed in a
// unit test) it returns an instruments value with nil fields; callers must
// nil-check before recording.
func cloudResourceListMetrics() *cloudResourceListInstruments {
	cloudResourceListInstrumentsOnce.Do(func() {
		meter := otel.Meter(cloudResourceListMeterName)
		inst := &cloudResourceListInstruments{}
		neo4jQueryBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
		if hist, err := meter.Float64Histogram(
			"eshu_dp_cloud_resource_list_duration_seconds",
			metric.WithDescription("Cloud resource list query duration for GET /api/v0/cloud/resources"),
			metric.WithUnit("s"),
			metric.WithExplicitBucketBoundaries(neo4jQueryBuckets...),
		); err == nil {
			inst.duration = hist
		}
		if counter, err := meter.Int64Counter(
			"eshu_dp_cloud_resource_list_errors_total",
			metric.WithDescription("Cloud resource list query errors for GET /api/v0/cloud/resources"),
		); err == nil {
			inst.errors = counter
		}
		rowBuckets := []float64{0, 1, 2, 5, 10, 25, 50, 100, 201}
		if hist, err := meter.Int64Histogram(
			"eshu_dp_cloud_resource_list_scanned_rows",
			metric.WithDescription("Owner-ledger candidate rows returned by the bounded cloud resource page selection"),
			metric.WithExplicitBucketBoundaries(rowBuckets...),
		); err == nil {
			inst.rowsScanned = hist
		}
		if hist, err := meter.Int64Histogram(
			"eshu_dp_cloud_resource_list_page_size",
			metric.WithDescription("Cloud resources returned by one GET /api/v0/cloud/resources page"),
			metric.WithExplicitBucketBoundaries(rowBuckets...),
		); err == nil {
			inst.pageSize = hist
		}
		if counter, err := meter.Int64Counter(
			"eshu_dp_cloud_resource_list_truncations_total",
			metric.WithDescription("Cloud resource list pages with another page available"),
		); err == nil {
			inst.truncations = counter
		}
		cloudResourceListInstrumentsVal = inst
	})
	return cloudResourceListInstrumentsVal
}

// recordCloudResourceList records duration, bounded row counts, page size,
// truncation, and errors. outcome is one of ok, store_error, graph_error, or
// parity_error; no resource identity or tenant value enters metric labels.
func recordCloudResourceList(
	ctx context.Context,
	start time.Time,
	rowsScanned int,
	pageSize int,
	truncated bool,
	outcome string,
) {
	inst := cloudResourceListMetrics()
	if inst == nil {
		return
	}
	if inst.duration != nil {
		inst.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("outcome", outcome),
		))
	}
	if inst.rowsScanned != nil {
		inst.rowsScanned.Record(ctx, int64(rowsScanned))
	}
	if inst.pageSize != nil {
		inst.pageSize.Record(ctx, int64(pageSize))
	}
	if truncated && inst.truncations != nil {
		inst.truncations.Add(ctx, 1)
	}
	if outcome != "ok" && inst.errors != nil {
		inst.errors.Add(ctx, 1, metric.WithAttributes(
			attribute.String("reason", outcome),
		))
	}
}

// canUseNeo4jCloudResourceSummary reports whether GET /api/v0/cloud/resources/summary
// can aggregate directly from projected :CloudResource nodes in Neo4j instead of
// scanning the Postgres graph_node_owner ledger. Unscoped non-origin summaries
// read directly from projected :CloudResource nodes — agreeing with the Postgres
// owner ledger once projection converges — while scoped callers and requests
// filtering or grouping by management_origin, owning_repo_id, or free-text q
// stay on the Postgres owner ledger.
func canUseNeo4jCloudResourceSummary(
	graph GraphQuery,
	access querycontract.RepositoryAccessFilter,
	groupBy string,
	filter cloudResourceListFilter,
) bool {
	return graph != nil &&
		!access.Scoped() &&
		filter.OwningRepoID == "" &&
		filter.Query == "" &&
		len(filter.Attributes) == 0 &&
		len(filter.AttributePrefix) == 0 &&
		filter.ManagementOrigin == "" &&
		groupBy != "management_origin"
}

const (
	cloudResourceSummaryNeo4jReason    = "grouped directly from projected CloudResource graph nodes (agrees with the owner ledger once projection converges; scoped, management_origin, owning_repo_id, and q reads stay on the Postgres owner ledger)"
	cloudResourceSummaryPostgresReason = "authorized and grouped from the current graph owner ledger, with each winning row's stamped scope generation re-checked active and in grant at query time (the legacy active-fact join serves until the owner-stamp backfill marker is recorded)"
)

func (h *InfraHandler) summarizeCloudResourcesFromNeo4j(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	groupBy string,
	filter cloudResourceListFilter,
	limit int,
	offset int,
) {
	cypher, params := buildCloudResourceNeo4jSummaryQuery(groupBy, filter)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		recordCloudResourceList(r.Context(), start, 0, 0, false, "graph_error")
		writeReadFailure(w, r, err, cloudResourceListCapability, cloudResourceSummaryFailedMessage)
		return
	}
	summary := decodeCloudResourceNeo4jSummary(rows, limit, offset)
	recordCloudResourceList(r.Context(), start, len(rows), len(summary.Groups), summary.Truncated, "ok")
	writeCloudResourceSummaryResponse(w, r, h.profile(), groupBy, filter, limit, offset, summary, cloudResourceSummaryNeo4jReason)
}

func buildCloudResourceNeo4jSummaryQuery(groupBy string, filter cloudResourceListFilter) (string, map[string]any) {
	predicates := []string{
		"coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'",
	}
	params := map[string]any{}
	if filter.Provider != "" {
		predicates = append(predicates, "n.collector_kind IN $provider_collector_kinds")
		params["provider_collector_kinds"] = cloudResourceProviderCollectorKinds(filter.Provider)
	}
	if filter.ResourceType != "" {
		predicates = append(predicates, "n.resource_type = $resource_type")
		params["resource_type"] = filter.ResourceType
	}
	if filter.Region != "" {
		predicates = append(predicates, "n.region = $region")
		params["region"] = filter.Region
	}
	if filter.AccountID != "" {
		predicates = append(predicates, "n.account_id = $account_id")
		params["account_id"] = filter.AccountID
	}
	if filter.ServiceKind != "" {
		predicates = append(predicates, "n.service_kind = $service_kind")
		params["service_kind"] = filter.ServiceKind
	}
	if filter.State != "" {
		predicates = append(predicates, "n.state = $state")
		params["state"] = filter.State
	}

	groupExpr := cloudResourceNeo4jSummaryGroupExpr(groupBy)
	cypher := "MATCH (n:CloudResource)\n" +
		"WHERE " + strings.Join(predicates, "\n  AND ") + "\n" +
		"WITH " + groupExpr + " AS key, count(n) AS count\n" +
		"RETURN key, count\n" +
		"ORDER BY count DESC, key ASC"
	return cypher, params
}

func cloudResourceNeo4jSummaryGroupExpr(groupBy string) string {
	switch groupBy {
	case "provider":
		return "CASE " +
			"WHEN n.collector_kind IS NULL OR trim(n.collector_kind) = '' THEN 'unknown' " +
			"WHEN toLower(trim(n.collector_kind)) IN ['aws', 'aws_cloud'] THEN 'aws' " +
			"WHEN toLower(trim(n.collector_kind)) IN ['gcp', 'gcp_cloud'] THEN 'gcp' " +
			"WHEN toLower(trim(n.collector_kind)) IN ['azure', 'azure_cloud'] THEN 'azure' " +
			"ELSE toLower(trim(n.collector_kind)) END"
	case "account_id":
		return "CASE WHEN n.account_id IS NOT NULL AND trim(n.account_id) <> '' THEN trim(n.account_id) ELSE 'unknown' END"
	case "service_kind":
		return "CASE WHEN n.service_kind IS NOT NULL AND trim(n.service_kind) <> '' THEN trim(n.service_kind) ELSE 'unknown' END"
	case "region":
		return "CASE WHEN n.region IS NOT NULL AND trim(n.region) <> '' THEN trim(n.region) ELSE 'unknown' END"
	default:
		return "CASE WHEN n.resource_type IS NOT NULL AND trim(n.resource_type) <> '' THEN trim(n.resource_type) ELSE 'unknown' END"
	}
}

func decodeCloudResourceNeo4jSummary(rows []map[string]any, limit, offset int) CloudResourceSummary {
	countsByKey := make(map[string]int64, len(rows))
	var total int64
	for _, row := range rows {
		c := int64(IntVal(row, "count"))
		if c < 0 {
			continue
		}
		key := strings.TrimSpace(StringVal(row, "key"))
		if key == "" {
			key = "unknown"
		}
		countsByKey[key] += c
		total += c
	}
	allGroups := make([]CloudResourceSummaryGroup, 0, len(countsByKey))
	for key, count := range countsByKey {
		allGroups = append(allGroups, CloudResourceSummaryGroup{Key: key, Count: count})
	}
	sort.Slice(allGroups, func(i, j int) bool {
		if allGroups[i].Count != allGroups[j].Count {
			return allGroups[i].Count > allGroups[j].Count
		}
		return allGroups[i].Key < allGroups[j].Key
	})
	totalGroups := len(allGroups)
	var groups []CloudResourceSummaryGroup
	if offset < totalGroups {
		groups = allGroups[offset:]
	}
	truncated := limit > 0 && len(groups) > limit
	if truncated {
		groups = groups[:limit]
	}
	return CloudResourceSummary{
		Total:          total,
		Groups:         groups,
		TotalGroups:    totalGroups,
		HasTotalGroups: true,
		Truncated:      truncated,
	}
}

func writeCloudResourceSummaryResponse(
	w http.ResponseWriter,
	r *http.Request,
	profile QueryProfile,
	groupBy string,
	filter cloudResourceListFilter,
	limit int,
	offset int,
	summary CloudResourceSummary,
	reason string,
) {
	groups := summary.Groups
	if groups == nil {
		groups = []CloudResourceSummaryGroup{}
	}
	var pageMeta pagination.Metadata
	if summary.HasTotalGroups {
		pageMeta = pagination.OffsetExact(len(groups), limit, offset, summary.TotalGroups, summary.Truncated, "")
	} else {
		pageMeta = pagination.OffsetLowerBound(len(groups), limit, offset, summary.Truncated, "")
	}
	scope := cloudResourceListScope(filter)
	if summary.IncludeCatalog {
		scope["include_catalog"] = "true"
	}
	body := map[string]any{
		"group_by":   groupBy,
		"total":      summary.Total,
		"groups":     groups,
		"count":      len(groups),
		"limit":      limit,
		"offset":     offset,
		"truncated":  summary.Truncated || summary.ScanTruncated,
		"scope":      scope,
		"pagination": pageMeta,
	}
	if summary.Truncated && len(groups) > 0 && offset+len(groups) <= cloudResourceSummaryMaxOffset {
		body["next_offset"] = offset + len(groups)
	} else {
		pageMeta.NextArgs = nil
		body["pagination"] = pageMeta
	}
	WriteSuccess(w, r, http.StatusOK, body, BuildTruthEnvelope(
		profile,
		cloudResourceListCapability,
		TruthBasisAuthoritativeGraph,
		reason,
	))
}

func normalizeCloudResourceAliasFilters(w http.ResponseWriter, filter *cloudResourceListFilter) bool {
	if filter.ProjectID != "" && filter.SubscriptionID != "" {
		WriteError(w, http.StatusBadRequest, "project_id and subscription_id cannot be combined")
		return false
	}
	if filter.ProjectID != "" {
		prov := strings.ToLower(filter.Provider)
		if prov != "" && prov != "gcp" && prov != "gcp_cloud" {
			WriteError(w, http.StatusBadRequest, "project_id requires provider=gcp")
			return false
		}
		if filter.AccountID != "" && filter.AccountID != filter.ProjectID {
			WriteError(w, http.StatusBadRequest, "account_id and project_id must match when both are provided")
			return false
		}
		if filter.Provider == "" {
			filter.Provider = "gcp"
		}
		filter.AccountID = filter.ProjectID
	}
	if filter.SubscriptionID != "" {
		prov := strings.ToLower(filter.Provider)
		if prov != "" && prov != "azure" && prov != "azure_cloud" {
			WriteError(w, http.StatusBadRequest, "subscription_id requires provider=azure")
			return false
		}
		if filter.AccountID != "" && filter.AccountID != filter.SubscriptionID {
			WriteError(w, http.StatusBadRequest, "account_id and subscription_id must match when both are provided")
			return false
		}
		if filter.Provider == "" {
			filter.Provider = "azure"
		}
		filter.AccountID = filter.SubscriptionID
	}
	return true
}
