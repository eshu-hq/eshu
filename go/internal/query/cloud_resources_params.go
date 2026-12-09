// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

var cloudResourceSearchTextExpr = migrations.CloudResourceOwnerSearchTextSQL("owner.")

const (
	cloudResourceSummaryDefaultLimit = 100
	cloudResourceSummaryMaxLimit     = 500
	cloudResourceSummaryDefaultGroup = "resource_type"
	cloudResourceQueryMinLength      = 3
)

func isValidCloudResourceManagementOrigin(v string) bool {
	return v == "declared" || v == "applied" || v == "observed"
}

func isValidCloudResourceSummaryGroupBy(v string) bool {
	return v == "resource_type" || v == "provider" || v == "account_id" || v == "region" || v == "management_origin"
}

// CloudResourceEnrichment holds bounded, allowlisted Postgres-derived metadata
// and IaC ownership fields for one CloudResource UID.
type CloudResourceEnrichment struct {
	ManagementOrigin      string
	OwningRepoID          string
	TerraformStateAddress string
	Attributes            map[string]any
}

// CloudResourceEnrichmentStore optionally hydrates allowlisted per-type
// attributes and IaC ownership metadata for an already-bounded page of UIDs.
type CloudResourceEnrichmentStore interface {
	EnrichCloudResources(
		ctx context.Context,
		identities []CloudResourceListIdentity,
		allScopes bool,
		allowedRepositoryIDs []string,
		allowedScopeIDs []string,
	) (map[string]CloudResourceEnrichment, error)
}

// CloudResourceSummaryFilter bounds the grouped cloud resource count query.
type CloudResourceSummaryFilter struct {
	GroupBy              string
	Provider             string
	ResourceType         string
	Region               string
	AccountID            string
	ServiceKind          string
	State                string
	ManagementOrigin     string
	OwningRepoID         string
	ExtraOwningRepoUIDs  []string
	Query                string
	Limit                int
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// CloudResourceSummaryGroup is one grouped count bucket from /cloud/resources/summary.
type CloudResourceSummaryGroup struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// CloudResourceSummary holds the grouped counts and total for /cloud/resources/summary.
type CloudResourceSummary struct {
	Total     int64
	Groups    []CloudResourceSummaryGroup
	Truncated bool
}

// CloudResourceSummaryStore executes grouped cloud resource summaries against
// the same tenant-grant-enforced owner ledger as ListCloudResourceIdentities.
type CloudResourceSummaryStore interface {
	SummarizeCloudResources(context.Context, CloudResourceSummaryFilter) (CloudResourceSummary, error)
}

// CloudResourceListPageResult carries the selected identity page alongside
// whether an internal bounded scan cap stopped before exhausting eligible rows.
type CloudResourceListPageResult struct {
	Identities    []CloudResourceListIdentity
	ScanTruncated bool
}

// CloudResourceListPageStore optionally exposes bounded-scan truncation
// metadata alongside CloudResourceListStore.ListCloudResourceIdentities.
type CloudResourceListPageStore interface {
	ListCloudResourceIdentityPage(context.Context, CloudResourceListPageFilter) (CloudResourceListPageResult, error)
}

func parseCloudResourceListLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	return parseBoundedCloudLimit(w, r, cloudResourceListDefaultLimit, cloudResourceListMaxLimit)
}

func parseCloudResourceSummaryLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	return parseBoundedCloudLimit(w, r, cloudResourceSummaryDefaultLimit, cloudResourceSummaryMaxLimit)
}

func parseBoundedCloudLimit(w http.ResponseWriter, r *http.Request, defaultLimit, maxLimit int) (int, bool) {
	raw := strings.TrimSpace(QueryParam(r, "limit"))
	if raw == "" {
		return defaultLimit, true
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxLimit {
		WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxLimit))
		return 0, false
	}
	return limit, true
}

func parseCloudResourceSummaryGroupBy(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(QueryParam(r, "group_by")))
	if raw == "" {
		return cloudResourceSummaryDefaultGroup, true
	}
	if !isValidCloudResourceSummaryGroupBy(raw) {
		WriteError(w, http.StatusBadRequest, "group_by must be one of: resource_type, provider, account_id, region, management_origin")
		return "", false
	}
	return raw, true
}

func cloudResourceListFilterFromRequest(r *http.Request) cloudResourceListFilter {
	return cloudResourceListFilter{
		Provider:         strings.TrimSpace(QueryParam(r, "provider")),
		ResourceType:     strings.TrimSpace(QueryParam(r, "resource_type")),
		Region:           strings.TrimSpace(QueryParam(r, "region")),
		AccountID:        strings.TrimSpace(QueryParam(r, "account_id")),
		ServiceKind:      strings.TrimSpace(QueryParam(r, "service_kind")),
		State:            strings.TrimSpace(QueryParam(r, "state")),
		ManagementOrigin: strings.ToLower(strings.TrimSpace(QueryParam(r, "management_origin"))),
		OwningRepoID:     strings.TrimSpace(QueryParam(r, "owning_repo_id")),
		Query:            strings.TrimSpace(QueryParam(r, "q")),
	}
}

func validateCloudResourceFilter(w http.ResponseWriter, filter cloudResourceListFilter) bool {
	if filter.ManagementOrigin != "" && !isValidCloudResourceManagementOrigin(filter.ManagementOrigin) {
		WriteError(w, http.StatusBadRequest, "management_origin must be one of: declared, applied, observed")
		return false
	}
	if filter.Query != "" && utf8.RuneCountInString(filter.Query) < cloudResourceQueryMinLength {
		WriteError(w, http.StatusBadRequest, "q must be at least 3 characters")
		return false
	}
	return true
}

func parseCloudResourceListCursor(w http.ResponseWriter, r *http.Request) (cloudResourceListCursor, bool) {
	values := r.URL.Query()
	hasResourceType := values.Has("after_resource_type")
	hasID := values.Has("after_id")
	if hasResourceType != hasID {
		WriteError(w, http.StatusBadRequest, "after_resource_type and after_id must be provided together")
		return cloudResourceListCursor{}, false
	}
	if !hasResourceType {
		return cloudResourceListCursor{}, true
	}
	afterResourceType := strings.TrimSpace(QueryParam(r, "after_resource_type"))
	afterID := strings.TrimSpace(QueryParam(r, "after_id"))
	if afterID == "" {
		WriteError(w, http.StatusBadRequest, "after_id must not be empty")
		return cloudResourceListCursor{}, false
	}
	return cloudResourceListCursor{AfterResourceType: afterResourceType, AfterID: afterID}, true
}

func cloudResourceListScope(filter cloudResourceListFilter) map[string]string {
	out := map[string]string{}
	for _, kv := range [][2]string{
		{"provider", filter.Provider},
		{"resource_type", filter.ResourceType},
		{"region", filter.Region},
		{"account_id", filter.AccountID},
		{"service_kind", filter.ServiceKind},
		{"state", filter.State},
		{"management_origin", filter.ManagementOrigin},
		{"owning_repo_id", filter.OwningRepoID},
		{"q", filter.Query},
	} {
		if kv[1] != "" {
			out[kv[0]] = kv[1]
		}
	}
	return out
}

func hasExtendedCloudResourceFilters(filter CloudResourceListPageFilter) bool {
	return filter.ServiceKind != "" || filter.State != "" ||
		filter.ManagementOrigin != "" || filter.OwningRepoID != "" || filter.Query != ""
}

type cloudResourceFactMatches struct {
	repoUIDs []string
	repoARNs []string
}

func cloudResourceActiveFactJoinAs(alias string) string {
	return "FROM fact_records AS " + alias +
		" JOIN ingestion_scopes AS scope ON scope.scope_id = " + alias + ".scope_id" +
		" JOIN scope_generations AS generation ON generation.generation_id = " + alias + ".generation_id"
}

func cloudResourceActiveFactWhereAs(alias string) string {
	return "AND scope.active_generation_id = " + alias + ".generation_id" +
		" AND generation.scope_id = scope.scope_id AND generation.status = 'active'" +
		" AND " + alias + ".is_tombstone = FALSE"
}

func cloudResourceActiveFactAuth(allScopes bool, allowedRepositoryIDs, allowedScopeIDs []string, bind func(any) string) string {
	if allScopes {
		return ""
	}
	repositories := bind(allowedRepositoryIDs)
	scopes := bind(allowedScopeIDs)
	return "\n          AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repositories + "::text[]))" +
		" OR fact.scope_id = ANY(" + scopes + "::text[]))"
}

func resolveEffectiveManagementOrigin(idOrigin, ownerOrigin string, hasState bool) string {
	idOrigin = strings.TrimSpace(idOrigin)
	ownerOrigin = strings.TrimSpace(ownerOrigin)
	switch {
	case idOrigin == "declared":
		return "declared"
	case idOrigin == "applied":
		return "applied"
	case idOrigin == "" && ownerOrigin == "declared":
		return "declared"
	case hasState:
		return "applied"
	case idOrigin != "":
		return idOrigin
	default:
		return ownerOrigin
	}
}

func appendExtendedCloudResourceFilterConditions(
	conditions []string,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
	bind func(any) string,
) []string {
	if filter.ServiceKind != "" {
		conditions = append(conditions, "owner.winning_row->>'service_kind' = "+bind(filter.ServiceKind))
	}
	if filter.State != "" {
		conditions = append(conditions, "owner.winning_row->>'state' = "+bind(filter.State))
	}
	if filter.Query != "" {
		likePattern := bind("%" + querycontract.EscapeLikeLiteral(strings.ToLower(filter.Query)) + "%")
		q := bind(filter.Query)
		conditions = append(conditions,
			cloudResourceSearchTextExpr+" LIKE "+likePattern+` ESCAPE '\'`,
			"(strpos(lower(COALESCE(owner.winning_row->>'name', '')), lower("+q+")) > 0"+
				" OR strpos(lower(owner.uid), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'arn', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'resource_type', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'service_name', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'service_kind', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'region', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'account_id', '')), lower("+q+")) > 0"+
				" OR strpos(lower(COALESCE(owner.winning_row->>'state', '')), lower("+q+")) > 0)",
		)
	}
	if filter.ManagementOrigin != "" {
		conditions = append(conditions, "owner.winning_row->>'management_origin' = "+bind(filter.ManagementOrigin))
	}
	if filter.OwningRepoID != "" {
		repoArg := bind(filter.OwningRepoID)
		clauses := []string{"owner.winning_row->>'owning_repo_id' = " + repoArg}
		if len(matches.repoUIDs) > 0 {
			clauses = append(clauses, "owner.uid = ANY("+bind(matches.repoUIDs)+"::text[])")
		}
		if len(matches.repoARNs) > 0 {
			clauses = append(clauses, cloudResourceOwnerRawIdentityExpr+" = ANY("+bind(matches.repoARNs)+"::text[])")
		}
		extraUIDs := mergeUniqueNonEmptyStrings(nil, filter.ExtraOwningRepoUIDs)
		if len(extraUIDs) > 0 {
			clauses = append(clauses,
				"(owner.uid = ANY("+bind(extraUIDs)+"::text[])"+
					" AND (COALESCE(owner.winning_row->>'owning_repo_id', '') = ''"+
					" OR owner.winning_row->>'owning_repo_id' = "+repoArg+"))",
			)
		}
		cond := "(" + strings.Join(clauses, " OR ") + ")"
		if !filter.AllScopes {
			cond += " AND (" + repoArg + " = ANY(" + bind(filter.AllowedRepositoryIDs) + "::text[]))"
		}
		conditions = append(conditions, cond)
	}
	return conditions
}

func cloudResourceProviderCollectorKinds(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "aws_cloud":
		return []string{"aws", "aws_cloud"}
	case "gcp", "gcp_cloud":
		return []string{"gcp", "gcp_cloud"}
	case "azure", "azure_cloud":
		return []string{"azure", "azure_cloud"}
	default:
		return []string{provider}
	}
}

func cloudResourceOwnerProviderCondition(provider string, bind func(any) string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aws", "aws_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['aws', 'aws_cloud'])"
	case "gcp", "gcp_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['gcp', 'gcp_cloud'])"
	case "azure", "azure_cloud":
		return "owner.winning_row->>'collector_kind' = ANY(ARRAY['azure', 'azure_cloud'])"
	default:
		return "owner.winning_row->>'collector_kind' = " + bind(provider)
	}
}

func cloudResourceTFStateRawAttrExpr(alias string) string {
	attr := alias + ".payload->'attributes'"
	return "COALESCE(NULLIF(btrim(" + attr + "->>'arn'), ''), NULLIF(btrim(" + attr + "->>'self_link'), ''), NULLIF(btrim(" + attr + "->>'id'), ''))"
}

func cloudResourceTFStateNormalizedGCPExpr(alias string) string {
	raw := cloudResourceTFStateRawAttrExpr(alias)
	return `regexp_replace(
    regexp_replace(` + raw + `, '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'),
    '^https://((?!www\.)[a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2'
  )`
}

func cloudResourceTFStateIdentityExpr(alias string) string {
	raw := cloudResourceTFStateRawAttrExpr(alias)
	return "CASE WHEN lower(" + raw + ") LIKE '/subscriptions/%' THEN lower(" + raw + ") ELSE " + cloudResourceTFStateNormalizedGCPExpr(alias) + " END"
}

func cloudResourceTFStateScanKeyExpr(alias string) string {
	raw := cloudResourceTFStateRawAttrExpr(alias)
	return `CASE WHEN ` + raw + ` IS NULL THEN NULL
  WHEN lower(` + raw + `) LIKE '/subscriptions/%' THEN lower(` + raw + `)
  WHEN ` + raw + ` LIKE 'https://www.googleapis.com/%' THEN regexp_replace(` + raw + `, '^https://www\.googleapis\.com/([a-z0-9-]+)/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2')
  WHEN ` + raw + ` LIKE 'https://%.googleapis.com/%' THEN regexp_replace(` + raw + `, '^https://([a-z0-9-]+)\.googleapis\.com/(?:v[0-9a-zA-Z_-]+|alpha|beta)/(.+)$', '//\1.googleapis.com/\2')
  ELSE ` + raw + ` END`
}

func cloudResourceTFStateMultiCloudPredicate(alias string) string {
	raw := cloudResourceTFStateRawAttrExpr(alias)
	return "(lower(" + raw + ") LIKE '/subscriptions/%' OR " + cloudResourceTFStateNormalizedGCPExpr(alias) + " LIKE '//%')"
}

func mergeUniqueNonEmptyStrings(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, item := range list {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				if _, dup := seen[trimmed]; !dup {
					seen[trimmed] = struct{}{}
					out = append(out, trimmed)
				}
			}
		}
	}
	return out
}

func resolveEnrichmentRows(
	ctx context.Context,
	queryer db.Queryer,
	targets map[string]cloudResourceEnrichTarget,
	rows db.Rows,
	allScopes bool,
	allowedRepoIDs []string,
) (map[string]CloudResourceEnrichment, error) {
	type parsedRow struct {
		origin, repo, stateAddr, driftScope, backendKind, locatorHash string
		attrs                                                         map[string]any
	}
	byKindKey := map[string]map[string]parsedRow{}
	var backendKeys []tfstatebackend.BackendLocatorKey
	for rows.Next() {
		var rowKind, key, origin, repo, stateAddr, driftScope, backendKind, locatorHash string
		var rawAttrs []byte
		if err := rows.Scan(&rowKind, &key, &origin, &repo, &stateAddr, &driftScope, &backendKind, &locatorHash, &rawAttrs); err != nil {
			return nil, fmt.Errorf("scan cloud resource enrichment: %w", err)
		}
		var decoded map[string]any
		if len(rawAttrs) > 0 {
			if err := json.Unmarshal(rawAttrs, &decoded); err != nil {
				return nil, fmt.Errorf("decode cloud resource attributes for %q: %w", key, err)
			}
		}
		if byKindKey[rowKind] == nil {
			byKindKey[rowKind] = map[string]parsedRow{}
		}
		byKindKey[rowKind][key] = parsedRow{
			origin: strings.TrimSpace(origin), repo: strings.TrimSpace(repo),
			stateAddr: strings.TrimSpace(stateAddr), driftScope: strings.TrimSpace(driftScope),
			backendKind: strings.TrimSpace(backendKind), locatorHash: strings.TrimSpace(locatorHash),
			attrs: decoded,
		}
		if rowKind == "state_match" && repo == "" && backendKind != "" && locatorHash != "" {
			backendKeys = append(backendKeys, tfstatebackend.BackendLocatorKey{BackendKind: backendKind, LocatorHash: locatorHash})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource enrichment: %w", err)
	}

	backendOwners := map[tfstatebackend.BackendLocatorKey]string{}
	if len(backendKeys) > 0 {
		resolved, err := tfstatebackend.NewResolver(tfstate.PostgresTerraformBackendQuery{DB: queryer}).ResolveConfigCommitsForBackends(ctx, backendKeys)
		if err != nil {
			return nil, fmt.Errorf("resolve terraform backend owners for cloud enrichment: %w", err)
		}
		for k, res := range resolved {
			if res.Err == nil && strings.TrimSpace(res.Anchor.RepoID) != "" {
				backendOwners[k] = strings.TrimSpace(res.Anchor.RepoID)
			}
		}
	}

	firstNonEmpty := func(vals ...string) string {
		for _, v := range vals {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
		return ""
	}
	out := make(map[string]CloudResourceEnrichment, len(targets))
	for uid, target := range targets {
		idRow := byKindKey["identity_fact"][uid]
		idRaw := byKindKey["identity_raw"][target.ARN]
		srcRow := byKindKey["source_fact"][target.SourceFactID]
		stRow, hasState := byKindKey["state_match"][target.ARN]
		if !hasState && strings.HasPrefix(strings.ToLower(target.ARN), "/subscriptions/") {
			stRow, hasState = byKindKey["state_match"][strings.ToLower(target.ARN)]
		}
		drUID := byKindKey["drift_uid"][uid]
		drARN := byKindKey["drift_arn"][target.ARN]
		backendOwner := backendOwners[tfstatebackend.BackendLocatorKey{BackendKind: stRow.backendKind, LocatorHash: stRow.locatorHash}]

		owningRepo := firstNonEmpty(
			idRow.repo, idRaw.repo, stRow.repo, backendOwner,
			drUID.repo, canonicalRepoFromDriftScope(drUID.driftScope),
			drARN.repo, canonicalRepoFromDriftScope(drARN.driftScope),
			target.OwnerRepo,
		)
		if !allowsOwningRepoID(allScopes, allowedRepoIDs, owningRepo) {
			owningRepo = ""
		}
		rawAttrs := srcRow.attrs
		if len(rawAttrs) == 0 {
			rawAttrs = idRow.attrs
		}
		if len(rawAttrs) == 0 {
			rawAttrs = idRaw.attrs
		}
		out[uid] = CloudResourceEnrichment{
			ManagementOrigin:      resolveEffectiveManagementOrigin(firstNonEmpty(idRow.origin, idRaw.origin), target.OwnerOrigin, hasState),
			OwningRepoID:          owningRepo,
			TerraformStateAddress: firstNonEmpty(idRow.stateAddr, idRaw.stateAddr, drUID.stateAddr, drARN.stateAddr, stRow.stateAddr, target.OwnerStateAddress),
			Attributes:            extractAllowlistedCloudResourceAttributes(target.ResourceType, rawAttrs),
		}
	}
	return out, nil
}

func cloudResourceSummaryGroupedCTE(groupExpr, fromClause, joins string, conditions []string) string {
	return "grouped AS (\n  SELECT " + groupExpr + " AS group_key, COUNT(*)::bigint AS group_count\n  " + fromClause + "\n  " + joins + "\n  WHERE " + strings.Join(conditions, "\n    AND ") + "\n  GROUP BY 1\n)"
}
