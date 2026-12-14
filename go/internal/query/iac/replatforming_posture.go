// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/iac/portability"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const (
	// ReplatformingPostureCapability gates GET /api/v0/replatforming/posture.
	ReplatformingPostureCapability = "replatforming.posture"
	// ReplatformingRogueResourcesCapability gates
	// GET /api/v0/replatforming/rogue-resources.
	ReplatformingRogueResourcesCapability = "replatforming.rogue_resources"

	replatformingRogueDefaultLimit = 50
	replatformingRogueMaxLimit     = 200
	replatformingRogueMaxOffset    = 10000
	replatformingBlockerCap        = 20

	replatformingPostureFailedMessage = "replatforming posture read failed"
	replatformingRogueFailedMessage   = "replatforming rogue resources read failed"
)

// replatformingPostureRow is one (provider, account, resource type) group.
type replatformingPostureRow struct {
	provider, accountID, resourceType                    string
	total, terraform, kubernetes, crossplane, iacManaged int
}

func (row replatformingPostureRow) rogue() int { return max(0, row.total-row.iacManaged) }

// handleReplatformingPosture answers GET /api/v0/replatforming/posture: an
// aggregated IaC coverage and migration-readiness view over CloudResource.
func (h *Handler) handleReplatformingPosture(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryReplatformingPosture,
		"GET /api/v0/replatforming/posture", ReplatformingPostureCapability)
	defer span.End()
	if !h.replatformingGraphReady(w, r, ReplatformingPostureCapability) {
		return
	}
	target, includeEphemeral, ok := parseReplatformingTargetAndEphemeral(w, r)
	if !ok {
		return
	}
	span.SetAttributes(attribute.String("replatforming.target_cloud", string(target)))
	filter := replatformingCloudFilter{
		provider:  querycontract.QueryParam(r, "provider"),
		accountID: querycontract.QueryParam(r, "account_id"),
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		querycontract.WriteSuccess(w, r, http.StatusOK,
			buildReplatformingPosture(nil, map[string]any{}, nil, target, includeEphemeral, false),
			querycontract.BuildTruthEnvelope(h.profile(), ReplatformingPostureCapability,
				querycontract.TruthBasisNoBackendRead, "scoped caller has no repository or scope grants; no graph read"))
		return
	}
	params := map[string]any{"group_limit": replatformingPostureGroupCap + 1}
	predicates := replatformingCloudWhere(access, filter, params)
	params = access.GraphParams(params)
	rows, err := h.Graph.Run(r.Context(), replatformingPostureCypher(predicates), params)
	if err != nil {
		writeIaCReadFailure(w, r, err, ReplatformingPostureCapability, replatformingPostureFailedMessage)
		return
	}
	footprint, err := h.Graph.RunSingle(r.Context(), replatformingFootprintCypher(access), access.GraphParams(map[string]any{}))
	if err != nil {
		writeIaCReadFailure(w, r, err, ReplatformingPostureCapability, replatformingPostureFailedMessage)
		return
	}
	truncated := len(rows) > replatformingPostureGroupCap
	if truncated {
		rows = rows[:replatformingPostureGroupCap]
	}
	span.SetAttributes(attribute.Int("replatforming.groups", len(rows)), attribute.Bool("replatforming.truncated", truncated))
	groups := make([]replatformingPostureRow, 0, len(rows))
	accountIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		acctID := querycontract.StringVal(row, "account_id")
		if acctID != "" {
			accountIDs = append(accountIDs, acctID)
		}
		groups = append(groups, replatformingPostureRow{
			provider:     querycontract.StringVal(row, "provider"),
			accountID:    acctID,
			resourceType: querycontract.StringVal(row, "resource_type"),
			total:        querycontract.IntVal(row, "total"),
			terraform:    querycontract.IntVal(row, "terraform_managed"),
			kubernetes:   querycontract.IntVal(row, "kubernetes_managed"),
			crossplane:   querycontract.IntVal(row, "crossplane_managed"),
			iacManaged:   querycontract.IntVal(row, "iac_managed"),
		})
	}
	accountNames := h.hydrateReplatformingAccountNames(r.Context(), access, accountIDs)
	querycontract.WriteSuccess(w, r, http.StatusOK,
		buildReplatformingPosture(groups, footprint, accountNames, target, includeEphemeral, truncated),
		querycontract.BuildTruthEnvelope(h.profile(), ReplatformingPostureCapability,
			querycontract.TruthBasisAuthoritativeGraph,
			"resolved from bounded CloudResource aggregates and IaC footprint counts"))
}

// buildReplatformingPosture folds the group rows into the posture envelope.
// Ephemeral types always count toward rogue_ephemeral_count; they enter
// totals, coverage, and the per-type rows only when includeEphemeral is set.
func buildReplatformingPosture(
	groups []replatformingPostureRow,
	footprintRow map[string]any,
	accountNames map[string]string,
	target portability.Target,
	includeEphemeral, truncated bool,
) map[string]any {
	summary := map[string]int{}
	type accountKey struct{ provider, accountID string }
	type typeKey struct{ provider, resourceType string }
	accounts := map[accountKey]map[string]int{}
	types := map[typeKey]*replatformingPostureRow{}
	for _, g := range groups {
		ephemeral := portability.IsEphemeral(g.resourceType)
		ak := accountKey{g.provider, g.accountID}
		if accounts[ak] == nil {
			accounts[ak] = map[string]int{}
		}
		if ephemeral {
			summary["rogue_ephemeral"] += g.rogue()
			accounts[ak]["rogue_ephemeral"] += g.rogue()
			if !includeEphemeral {
				continue
			}
		} else {
			summary["rogue_actionable"] += g.rogue()
			accounts[ak]["rogue_actionable"] += g.rogue()
		}
		summary["total"] += g.total
		summary["iac"] += g.iacManaged
		summary["terraform"] += g.terraform
		summary["kubernetes"] += g.kubernetes
		summary["crossplane"] += g.crossplane
		accounts[ak]["total"] += g.total
		accounts[ak]["iac"] += g.iacManaged
		tk := typeKey{g.provider, g.resourceType}
		if types[tk] == nil {
			types[tk] = &replatformingPostureRow{provider: g.provider, resourceType: g.resourceType}
		}
		types[tk].total += g.total
		types[tk].iacManaged += g.iacManaged
	}

	byAccount := make([]map[string]any, 0, len(accounts))
	for key, counts := range accounts {
		row := map[string]any{
			"provider": key.provider, "account_id": key.accountID,
			"total": counts["total"], "managed_by_iac": counts["iac"],
			"rogue_actionable": counts["rogue_actionable"], "rogue_ephemeral": counts["rogue_ephemeral"],
			"iac_coverage_percent": coveragePercent(counts["iac"], counts["total"]),
		}
		if name := accountNames[key.accountID]; name != "" {
			row["account_name"] = name
		}
		byAccount = append(byAccount, row)
	}
	slices.SortFunc(byAccount, func(a, b map[string]any) int {
		return cmp.Or(cmp.Compare(a["provider"].(string), b["provider"].(string)),
			cmp.Compare(a["account_id"].(string), b["account_id"].(string)))
	})

	typeRows := make([]*replatformingPostureRow, 0, len(types))
	for _, row := range types {
		typeRows = append(typeRows, row)
	}
	slices.SortFunc(typeRows, func(a, b *replatformingPostureRow) int {
		return cmp.Or(cmp.Compare(b.rogue(), a.rogue()), cmp.Compare(a.provider, b.provider),
			cmp.Compare(a.resourceType, b.resourceType))
	})
	byType := make([]map[string]any, 0, len(typeRows))
	readiness := map[portability.Tier]map[string]int{}
	for _, tier := range []portability.Tier{portability.TierPortable, portability.TierManagedEquivalent, portability.TierDeepCoupling} {
		readiness[tier] = map[string]int{"iac_managed": 0, "rogue": 0, "total": 0}
	}
	blockers := make([]map[string]any, 0, replatformingBlockerCap)
	for _, row := range typeRows {
		class := portability.Classify(row.resourceType, target)
		ephemeral := portability.IsEphemeral(row.resourceType)
		byType = append(byType, map[string]any{
			"provider": row.provider, "resource_type": row.resourceType,
			"total": row.total, "managed_by_iac": row.iacManaged, "rogue_count": row.rogue(),
			"ephemeral":        ephemeral,
			"portability_tier": class.PortabilityTier, "target_equivalent": class.TargetEquivalent,
			"migration_effort": class.MigrationEffort, "migration_notes": class.MigrationNotes,
		})
		tier := readiness[class.PortabilityTier]
		tier["iac_managed"] += row.iacManaged
		tier["rogue"] += row.rogue()
		tier["total"] += row.total
		if !ephemeral && row.rogue() > 0 && len(blockers) < replatformingBlockerCap {
			blockers = append(blockers, map[string]any{
				"provider": row.provider, "resource_type": row.resourceType, "rogue_count": row.rogue(),
				"portability_tier": class.PortabilityTier, "migration_effort": class.MigrationEffort,
			})
		}
	}

	footprint := make(map[string]int, len(replatformingFootprintLabels))
	for _, entry := range replatformingFootprintLabels {
		footprint[entry.key] = querycontract.IntVal(footprintRow, entry.key)
	}
	return map[string]any{
		"analysis_status":   "replatforming_posture",
		"target_cloud":      string(target),
		"include_ephemeral": includeEphemeral,
		"summary": map[string]any{
			"total_cloud_resources":  summary["total"],
			"managed_by_iac":         summary["iac"],
			"managed_by_terraform":   summary["terraform"],
			"managed_by_kubernetes":  summary["kubernetes"],
			"managed_by_crossplane":  summary["crossplane"],
			"rogue_actionable_count": summary["rogue_actionable"],
			"rogue_ephemeral_count":  summary["rogue_ephemeral"],
			"iac_coverage_percent":   coveragePercent(summary["iac"], summary["total"]),
		},
		"iac_footprint": footprint,
		"migration_readiness": map[string]any{
			"target_cloud":               string(target),
			"portable":                   readiness[portability.TierPortable],
			"managed_equivalent":         readiness[portability.TierManagedEquivalent],
			"deep_coupling":              readiness[portability.TierDeepCoupling],
			"codify_first_blockers":      summary["rogue_actionable"],
			"codify_first_blocker_types": blockers,
		},
		"by_account":       byAccount,
		"by_resource_type": byType,
		"limitations":      replatformingPostureLimitations(includeEphemeral, truncated),
	}
}

func replatformingPostureLimitations(includeEphemeral, truncated bool) []string {
	limits := []string{
		"crossplane management is read from CloudResource.managed_by, which no collector writes today, so managed_by_crossplane is 0 until one does; the graph has no Crossplane claim-to-CloudResource edge",
		"kubernetes management covers BACKED_BY, EXPOSED_VIA, and READS_REMOTE_SECRET edges from Kubernetes nodes, PVCs, ingresses, gateway routes, and external secrets",
		"portability tiers come from a static resource-type catalog; unknown types default to managed_equivalent with medium effort",
	}
	if !includeEphemeral {
		limits = append(limits, "ephemeral resource types are excluded from totals, coverage, and by_resource_type; their unmanaged count is reported as rogue_ephemeral_count")
	}
	if truncated {
		limits = append(limits, "posture aggregate truncated at "+strconv.Itoa(replatformingPostureGroupCap)+" provider/account/resource-type groups; narrow with provider or account_id")
	}
	return limits
}

// coveragePercent returns managed/total as a percentage rounded to one
// decimal, or 0 for an empty total.
func coveragePercent(managed, total int) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round(float64(managed)*1000/float64(total)) / 10
}

// handleReplatformingRogueResources answers
// GET /api/v0/replatforming/rogue-resources: a bounded page of CloudResource
// nodes no IaC evidence path manages.
func (h *Handler) handleReplatformingRogueResources(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(r, telemetry.SpanQueryReplatformingRogueResources,
		"GET /api/v0/replatforming/rogue-resources", ReplatformingRogueResourcesCapability)
	defer span.End()
	if !h.replatformingGraphReady(w, r, ReplatformingRogueResourcesCapability) {
		return
	}
	target, includeEphemeral, ok := parseReplatformingTargetAndEphemeral(w, r)
	if !ok {
		return
	}
	limit, ok := replatformingBoundedInt(w, r, "limit", replatformingRogueDefaultLimit, 1, replatformingRogueMaxLimit)
	if !ok {
		return
	}
	offset, ok := replatformingBoundedInt(w, r, "offset", 0, 0, replatformingRogueMaxOffset)
	if !ok {
		return
	}
	filter := replatformingCloudFilter{
		provider:         querycontract.QueryParam(r, "provider"),
		accountID:        querycontract.QueryParam(r, "account_id"),
		resourceType:     querycontract.QueryParam(r, "resource_type"),
		query:            querycontract.QueryParam(r, "q"),
		excludeEphemeral: !includeEphemeral,
	}
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		querycontract.WriteSuccess(w, r, http.StatusOK,
			replatformingRogueResponse(nil, nil, 0, target, includeEphemeral, limit, offset, false),
			querycontract.BuildTruthEnvelope(h.profile(), ReplatformingRogueResourcesCapability,
				querycontract.TruthBasisNoBackendRead, "scoped caller has no repository or scope grants; no graph read"))
		return
	}
	params := map[string]any{}
	predicates := replatformingRoguePredicates(replatformingCloudWhere(access, filter, params))
	params = access.GraphParams(params)
	countRow, err := h.Graph.RunSingle(r.Context(), replatformingRogueCountCypher(predicates), params)
	if err != nil {
		writeIaCReadFailure(w, r, err, ReplatformingRogueResourcesCapability, replatformingRogueFailedMessage)
		return
	}
	pageParams := make(map[string]any, len(params)+2)
	for key, value := range params {
		pageParams[key] = value
	}
	pageParams["offset"] = offset
	pageParams["limit"] = limit + 1
	rows, err := h.Graph.Run(r.Context(), replatformingRoguePageCypher(predicates), pageParams)
	if err != nil {
		writeIaCReadFailure(w, r, err, ReplatformingRogueResourcesCapability, replatformingRogueFailedMessage)
		return
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	totalCount := querycontract.IntVal(countRow, "total_count")
	accountIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		if acctID := querycontract.StringVal(row, "account_id"); acctID != "" {
			accountIDs = append(accountIDs, acctID)
		}
	}
	accountNames := h.hydrateReplatformingAccountNames(r.Context(), access, accountIDs)
	span.SetAttributes(attribute.Int("replatforming.rogue_total", totalCount), attribute.Bool("replatforming.truncated", truncated))
	querycontract.WriteSuccess(w, r, http.StatusOK,
		replatformingRogueResponse(rows, accountNames, totalCount, target, includeEphemeral, limit, offset, truncated),
		querycontract.BuildTruthEnvelope(h.profile(), ReplatformingRogueResourcesCapability,
			querycontract.TruthBasisAuthoritativeGraph,
			"resolved from a bounded, ordered page of CloudResource nodes without IaC management evidence"))
}

func replatformingRogueResponse(
	rows []map[string]any,
	accountNames map[string]string,
	totalCount int,
	target portability.Target,
	includeEphemeral bool,
	limit, offset int,
	truncated bool,
) map[string]any {
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		resourceType := querycontract.StringVal(row, "resource_type")
		acctID := querycontract.StringVal(row, "account_id")
		class := portability.Classify(resourceType, target)
		item := map[string]any{
			"uid": querycontract.StringVal(row, "uid"), "name": querycontract.StringVal(row, "name"),
			"resource_id": querycontract.StringVal(row, "resource_id"), "resource_type": resourceType,
			"provider": querycontract.StringVal(row, "provider"), "account_id": acctID,
			"region": querycontract.StringVal(row, "region"), "arn": querycontract.StringVal(row, "arn"),
			"ephemeral":        portability.IsEphemeral(resourceType),
			"portability_tier": class.PortabilityTier, "target_equivalent": class.TargetEquivalent,
			"migration_effort": class.MigrationEffort, "migration_notes": class.MigrationNotes,
		}
		if name := accountNames[acctID]; name != "" {
			item["account_name"] = name
		}
		items = append(items, item)
	}
	resp := map[string]any{
		"target_cloud":      string(target),
		"include_ephemeral": includeEphemeral,
		"resources":         items,
		"count":             len(items),
		"total_count":       totalCount,
		"limit":             limit,
		"offset":            offset,
		"truncated":         truncated,
	}
	pageMeta := pagination.OffsetExact(len(items), limit, offset, totalCount, truncated, "")
	// A continuation past the offset cap would be rejected with 400, so it is
	// never offered.
	if truncated && len(items) > 0 && offset+len(items) <= replatformingRogueMaxOffset {
		resp["next_offset"] = offset + len(items)
	} else {
		pageMeta.NextArgs = nil
	}
	resp["pagination"] = pageMeta
	return resp
}

// replatformingGraphReady answers the capability and graph-wiring gates and
// reports whether the handler may continue.
func (h *Handler) replatformingGraphReady(w http.ResponseWriter, r *http.Request, capability string) bool {
	if querycontract.CapabilityUnsupported(h.profile(), capability) {
		querycontract.WriteContractError(w, r, http.StatusNotImplemented,
			"replatforming posture requires the authoritative cloud and IaC graph",
			querycontract.ErrorCodeUnsupportedCapability, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	if h == nil || h.Graph == nil {
		querycontract.WriteContractError(w, r, http.StatusServiceUnavailable,
			"replatforming posture requires a graph backend",
			querycontract.ErrorCodeBackendUnavailable, capability, h.profile(), querycontract.RequiredProfile(capability))
		return false
	}
	return true
}

// parseReplatformingTargetAndEphemeral validates target_cloud and
// include_ephemeral, answering 400 on a bad value.
func parseReplatformingTargetAndEphemeral(w http.ResponseWriter, r *http.Request) (portability.Target, bool, bool) {
	target, err := portability.ParseTarget(querycontract.QueryParam(r, "target_cloud"))
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return "", false, false
	}
	switch raw := strings.ToLower(querycontract.QueryParam(r, "include_ephemeral")); raw {
	case "", "false":
		return target, false, true
	case "true":
		return target, true, true
	default:
		querycontract.WriteError(w, http.StatusBadRequest, "include_ephemeral must be true or false")
		return "", false, false
	}
}

// replatformingBoundedInt parses an optional integer query parameter within
// [lo, hi], answering 400 when it is malformed or out of range.
func replatformingBoundedInt(w http.ResponseWriter, r *http.Request, key string, fallback, lo, hi int) (int, bool) {
	raw := querycontract.QueryParam(r, key)
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < lo || value > hi {
		querycontract.WriteError(w, http.StatusBadRequest,
			key+" must be an integer between "+strconv.Itoa(lo)+" and "+strconv.Itoa(hi))
		return 0, false
	}
	return value, true
}
