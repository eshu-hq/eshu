// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	packageRegistryPackagesCapability         = "package_registry.packages.list"
	packageRegistryVersionsCapability         = "package_registry.versions.list"
	packageRegistryDependenciesCapability     = "package_registry.dependencies.list"
	packageRegistryCorrelationsCapability     = "package_registry.correlations.list"
	packageRegistryDependencyChainsCapability = "package_registry.dependency_chains.list"
	packageRegistryMaxLimit                   = 200
	packageRegistryDependencyReadTimeout      = 10 * time.Second
)

// Handler exposes graph-backed package registry identity reads.
type Handler struct {
	Neo4j        querycontract.GraphQuery
	Content      querycontract.ContentStore
	Correlations CorrelationStore
	Aggregates   AggregateStore
	// CollectorReadiness answers the configured-collector probe for the gated
	// package-registry list tools so an empty page reports not_configured when
	// the package_registry collector is disabled. It is optional: a nil store
	// leaves the collector_readiness envelope off the response.
	CollectorReadiness querycontract.CollectorListReadinessStore
	Profile            querycontract.QueryProfile
}

// PackageResult is one package identity materialized from
// registry facts. Repository ownership is intentionally absent until reducer
// correlation admits it.
type PackageResult struct {
	PackageID        string `json:"package_id"`
	Ecosystem        string `json:"ecosystem,omitempty"`
	Registry         string `json:"registry,omitempty"`
	Namespace        string `json:"namespace,omitempty"`
	NormalizedName   string `json:"normalized_name,omitempty"`
	PURL             string `json:"purl,omitempty"`
	BOMRef           string `json:"bom_ref,omitempty"`
	PackageManager   string `json:"package_manager,omitempty"`
	SourcePath       string `json:"source_path,omitempty"`
	SourceSpecificID string `json:"source_specific_id,omitempty"`
	Visibility       string `json:"visibility,omitempty"`
	SourceConfidence string `json:"source_confidence,omitempty"`
	VersionCount     int    `json:"version_count"`
	// VulnerabilityHints are registry-reported advisory hints, capped at
	// packageRegistryVulnerabilityHintMaxPerPackage. They are provenance
	// metadata, never supply_chain_impact findings.
	VulnerabilityHints          []VulnerabilityHintResult `json:"vulnerability_hints,omitempty"`
	VulnerabilityHintsTruncated bool                      `json:"vulnerability_hints_truncated,omitempty"`
}

// VersionResult is one package version identity materialized
// from registry facts.
type VersionResult struct {
	VersionID      string `json:"version_id"`
	PackageID      string `json:"package_id"`
	Version        string `json:"version,omitempty"`
	PURL           string `json:"purl,omitempty"`
	BOMRef         string `json:"bom_ref,omitempty"`
	PackageManager string `json:"package_manager,omitempty"`
	PublishedAt    string `json:"published_at,omitempty"`
	IsYanked       bool   `json:"is_yanked"`
	IsUnlisted     bool   `json:"is_unlisted"`
	IsDeprecated   bool   `json:"is_deprecated"`
	IsRetracted    bool   `json:"is_retracted"`
}

// DependencyResult is one package-native dependency edge
// reported by package registry metadata and materialized through the graph.
type DependencyResult struct {
	DependencyID         string   `json:"dependency_id"`
	SourcePackageID      string   `json:"source_package_id"`
	SourceVersionID      string   `json:"source_version_id"`
	Version              string   `json:"version,omitempty"`
	DependencyPackageID  string   `json:"dependency_package_id"`
	DependencyEcosystem  string   `json:"dependency_ecosystem,omitempty"`
	DependencyRegistry   string   `json:"dependency_registry,omitempty"`
	DependencyNamespace  string   `json:"dependency_namespace,omitempty"`
	DependencyNormalized string   `json:"dependency_normalized,omitempty"`
	DependencyPURL       string   `json:"dependency_purl,omitempty"`
	DependencyBOMRef     string   `json:"dependency_bom_ref,omitempty"`
	DependencyManager    string   `json:"dependency_manager,omitempty"`
	DependencyRange      string   `json:"dependency_range,omitempty"`
	DependencyType       string   `json:"dependency_type,omitempty"`
	TargetFramework      string   `json:"target_framework,omitempty"`
	Marker               string   `json:"marker,omitempty"`
	Optional             bool     `json:"optional"`
	Excluded             bool     `json:"excluded"`
	SourceConfidence     string   `json:"source_confidence,omitempty"`
	CollectorKind        string   `json:"collector_kind,omitempty"`
	CollectorInstanceID  string   `json:"collector_instance_id,omitempty"`
	CorrelationAnchors   []string `json:"correlation_anchors,omitempty"`
}

// Mount registers package registry query routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/package-registry/packages", h.listPackages)
	mux.HandleFunc("GET /api/v0/package-registry/versions", h.listVersions)
	mux.HandleFunc("GET /api/v0/package-registry/dependencies", h.listDependencies)
	mux.HandleFunc("GET /api/v0/package-registry/correlations", h.listCorrelations)
	mux.HandleFunc("GET /api/v0/package-registry/dependency-chains", h.listDependencyChains)
	h.packageRegistryAggregateRoutes(mux)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil || h.Profile == "" {
		return querycontract.ProfileProduction
	}
	return h.Profile
}

func (h *Handler) listPackages(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryPackageRegistryPackages,
		"GET /api/v0/package-registry/packages",
		packageRegistryPackagesCapability,
	)
	defer span.End()

	if h.unsupported(w, r, packageRegistryPackagesCapability) {
		return
	}
	limit, ok := requiredPackageRegistryLimit(w, r)
	if !ok {
		return
	}
	packageID := querycontract.QueryParam(r, "package_id")
	ecosystem := querycontract.QueryParam(r, "ecosystem")
	name := querycontract.QueryParam(r, "name")
	if packageID == "" && name != "" && ecosystem == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "ecosystem is required when name is provided")
		return
	}
	if packageID == "" && ecosystem == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "package_id or ecosystem is required")
		return
	}
	rawCursor := querycontract.QueryParam(r, "cursor")
	hasCursor := rawCursor != ""
	var after *packageListCursor
	if hasCursor {
		decoded, err := decodePackageListCursor(rawCursor, packageID, ecosystem, name)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}
	gate, handled := packageRegistryPackagesGate(w, r, h, span, packageID, ecosystem, name, limit)
	if handled {
		return
	}
	packageID = gate.packageID
	redactSourcePath := gate.redactSourcePath
	// nameAnchorRedactByID is set only for the scoped name+ecosystem branch:
	// normalized_name is not a unique package identity within an ecosystem,
	// so the read below returns EVERY package sharing the anchor and this
	// map (built by gating each candidate individually) decides, per row,
	// whether it is allowed and whether its source_path must be redacted.
	nameAnchorRedactByID := gate.nameAnchorRedactByID

	var cypher string
	var params map[string]any
	switch {
	case gate.useScopedEcosystemCypher:
		cypher, params = packageRegistryPackagesScopedEcosystemCypher(ecosystem, after, limit+1)
	case len(gate.nameAnchorAllowedIDs) > 0:
		cypher, params = packageRegistryPackagesScopedNameCypher(ecosystem, name, gate.nameAnchorAllowedIDs, after, limit+1)
	default:
		cypher, params = packageRegistryPackagesCypher(packageID, ecosystem, name, after, limit+1)
	}
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackagesQueryFailedMessage)
		return
	}
	results := make([]PackageResult, 0, len(rows))
	identityIssues := make([]IdentityIssue, 0)
	// nameAnchorCandidatesTruncated forces truncated=true even when the
	// returned page fits under limit: it means the name+ecosystem anchor
	// itself was capped (packageRegistryNameAnchorCandidateLimit), so this
	// response cannot be presented as a complete candidate set.
	truncated := gate.nameAnchorCandidatesTruncated
	observedMore := false
	var cursorRow map[string]any
	for _, row := range rows {
		result, issue := packageRegistryPackageResultFromRow(row)
		if issue != nil {
			if nameAnchorRedactByID != nil {
				// The name+ecosystem branch cannot look up this row's grant
				// status (packageRegistryPackageResultFromRow already failed
				// to extract a package_id, so there is no key for
				// nameAnchorRedactByID): fail closed on every metadata field
				// this issue carries, not just source_path. A malformed row
				// sharing the requested name could belong to a
				// private/unknown package the caller has no grant for, and
				// registry/namespace/purl/package_manager/source_specific_id/
				// source_confidence/version_count are as much a metadata leak
				// as source_path is.
				redactPackageRegistryIdentityIssueMetadata(issue)
			} else if redactSourcePath {
				issue.SourcePath = ""
			}
			identityIssues = append(identityIssues, *issue)
			continue
		}
		rowRedact := redactSourcePath
		if nameAnchorRedactByID != nil {
			redact, allowed := nameAnchorRedactByID[result.PackageID]
			if !allowed {
				// Defense-in-depth drop if an ungranted row ever reaches Go
				// (Cypher already filters `p.uid IN $allowed_package_ids`
				// before ORDER BY / LIMIT). Never advance cursorRow on a
				// denied row.
				continue
			}
			rowRedact = redact
		}
		if len(results) == limit {
			truncated = true
			observedMore = true
			continue
		}
		if rowRedact {
			result.SourcePath = ""
		}
		results = append(results, result)
		cursorRow = row
	}
	if err := h.attachPackageVersionCounts(r.Context(), results); err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackageVersionCountsFailedMessage)
		return
	}
	if err := h.attachPackageVulnerabilityHints(r.Context(), results); err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackageVulnerabilityHintsFailedMessage)
		return
	}
	body := map[string]any{
		"packages":        results,
		"identity_issues": identityIssues,
		"count":           len(results),
		"limit":           limit,
		"truncated":       truncated,
	}
	var nextArgs map[string]any
	if truncated && cursorRow != nil {
		cursorPkgID := strings.TrimSpace(querycontract.StringVal(cursorRow, "package_id"))
		cursorName := querycontract.StringVal(cursorRow, "normalized_name")
		cursorNameNull := rawRowPropertyNull(cursorRow, "normalized_name")
		if token, err := encodePackageListCursor(packageID, ecosystem, name, cursorName, cursorNameNull, cursorPkgID); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBoundScan(len(results), limit, hasCursor, truncated, observedMore, nextArgs, "count_package_registry_packages")
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorPackageRegistry, len(results), truncated)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		packageRegistryPackagesCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved from package registry package identity graph nodes",
	))
}

func (h *Handler) listVersions(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryPackageRegistryVersions,
		"GET /api/v0/package-registry/versions",
		packageRegistryVersionsCapability,
	)
	defer span.End()

	if h.unsupported(w, r, packageRegistryVersionsCapability) {
		return
	}
	limit, ok := requiredPackageRegistryLimit(w, r)
	if !ok {
		return
	}
	packageID := querycontract.QueryParam(r, "package_id")
	if packageID == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "package_id is required")
		return
	}
	rawCursor := querycontract.QueryParam(r, "cursor")
	hasCursor := rawCursor != ""
	var after *versionListCursor
	if hasCursor {
		decoded, err := decodeVersionListCursor(rawCursor, packageID)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		after = decoded
	}
	if packageRegistryVersionsGate(w, r, h, span, packageID, limit) {
		return
	}

	cypher, params := packageRegistryVersionsCypher(packageID, after, limit+1)
	rows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryVersionsCapability, packageRegistryVersionsQueryFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	results := make([]VersionResult, 0, len(rows))
	for _, row := range rows {
		results = append(results, VersionResult{
			VersionID:      querycontract.StringVal(row, "version_id"),
			PackageID:      querycontract.StringVal(row, "package_id"),
			Version:        querycontract.StringVal(row, "version"),
			PURL:           querycontract.StringVal(row, "purl"),
			BOMRef:         querycontract.StringVal(row, "bom_ref"),
			PackageManager: querycontract.StringVal(row, "package_manager"),
			PublishedAt:    packageRegistryTimestampVal(row, "published_at"),
			IsYanked:       querycontract.BoolVal(row, "is_yanked"),
			IsUnlisted:     querycontract.BoolVal(row, "is_unlisted"),
			IsDeprecated:   querycontract.BoolVal(row, "is_deprecated"),
			IsRetracted:    querycontract.BoolVal(row, "is_retracted"),
		})
	}
	body := map[string]any{
		"versions":  results,
		"count":     len(results),
		"limit":     limit,
		"truncated": truncated,
	}
	var nextArgs map[string]any
	if truncated && len(rows) > 0 {
		lastRaw := rows[len(rows)-1]
		lastRes := results[len(results)-1]
		if token, err := encodeVersionListCursor(packageID, lastRes.Version, rawRowPropertyNull(lastRaw, "version"), lastRes.VersionID); err == nil {
			body["next_cursor"] = token
			nextArgs = map[string]any{"cursor": token}
		}
	}
	body["pagination"] = pagination.CursorLowerBound(len(results), limit, hasCursor, truncated, nextArgs, "")
	attachCollectorListReadiness(r.Context(), body, h.CollectorReadiness, scope.CollectorPackageRegistry, len(results), truncated)
	querycontract.WriteSuccess(w, r, http.StatusOK, body, querycontract.BuildTruthEnvelope(
		h.profile(),
		packageRegistryVersionsCapability,
		querycontract.TruthBasisAuthoritativeGraph,
		"resolved from package registry package-version identity graph nodes",
	))
}

// attachPackageVersionCounts resolves version counts (PackageVersion nodes by
// package_id) for one page of packages as a separate query and zero-fills any
// package uid absent from the result. The count is deliberately not folded
// into the anchor reads as OPTIONAL MATCH + count(v): the pinned NornicDB
// ignores the ORDER BY/LIMIT that follow such an aggregate (see
// docs/public/reference/nornicdb-aggregate-order-limit.md and
// docs/public/reference/nornicdb-pitfalls.md). Skips the round trip entirely
// when the page is empty.
func (h *Handler) attachPackageVersionCounts(
	ctx context.Context,
	results []PackageResult,
) error {
	packageIDs := make([]string, len(results))
	for i, result := range results {
		packageIDs[i] = result.PackageID
	}
	counts, err := VersionCountsByPackageID(ctx, h.Neo4j, packageIDs)
	if err != nil {
		return err
	}
	for i := range results {
		results[i].VersionCount = counts[results[i].PackageID]
	}
	return nil
}

func (h *Handler) unsupported(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"package registry queries require authoritative graph mode",
			querycontract.ErrorCodeUnsupportedCapability,
			capability,
			h.profile(),
			querycontract.RequiredProfile(capability),
		)
		return true
	}
	return false
}

func packageRegistryTimestampVal(row map[string]any, key string) string {
	value, ok := row[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case time.Time:
		if typed.IsZero() {
			return ""
		}
		return typed.UTC().Format(time.RFC3339)
	case interface{ Time() time.Time }:
		timestamp := typed.Time()
		if timestamp.IsZero() {
			return ""
		}
		return timestamp.UTC().Format(time.RFC3339)
	default:
		return querycontract.StringVal(row, key)
	}
}

func requiredPackageRegistryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "limit is required")
		return 0, false
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 || limit > packageRegistryMaxLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", packageRegistryMaxLimit))
		return 0, false
	}
	return limit, true
}
