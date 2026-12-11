// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"net/http"
	"sort"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) listCloudflareEdge(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityEdgeCloudflare,
		routeSecurityEdgeCloudflare,
		CapabilitySecurityEdgeCloudflare,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordCloudflareEdgeDuration(r.Context(), start, outcome)
		recordCloudflareEdgeError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityEdgeCloudflare) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"Cloudflare edge posture query requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityEdgeCloudflare,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityEdgeCloudflare),
		)
		return
	}

	pq, err := parseCloudflareEdgeParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCloudflareEdgeDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := CloudflareEdgeResponse{
			DNSRecords:  []CloudflareDNSRecordPosture{},
			Zones:       []CloudflareResourceRef{},
			WAFRulesets: []CloudflareResourceRef{},
			AccessApps:  []CloudflareResourceRef{},
			Limit:       pq.Limit,
			Offset:      pq.Offset,
			Filters:     pq.Filters,
			Scoped:      true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityEdgeCloudflare,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	dnsCypher, dnsParams := buildCloudflareDNSRecordsQuery(access, pq)
	dnsRows, err := h.Neo4j.Run(r.Context(), dnsCypher, dnsParams)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityEdgeCloudflare) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "Cloudflare edge DNS query failed")
		return
	}
	truncated := false
	if len(dnsRows) > pq.Limit {
		truncated = true
		dnsRows = dnsRows[:pq.Limit]
	}

	sumCypher, sumParams := buildCloudflareDNSSummaryQuery(access, pq.Filters)
	sumRow, err := h.Neo4j.RunSingle(r.Context(), sumCypher, sumParams)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityEdgeCloudflare) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "Cloudflare edge summary query failed")
		return
	}

	zones, wafRulesets, accessApps, invOmissions, invTrunc, err := h.fetchCloudflareInventory(r.Context(), access, pq.Filters.AccountID)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityEdgeCloudflare) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "Cloudflare edge inventory query failed")
		return
	}
	if invTrunc {
		truncated = true
	}

	records, originUIDs := decodeCloudflareDNSRows(dnsRows)
	totalDownstreamToxicHosts := 0
	if uniqueOrigins := dedupSortedNonEmpty(originUIDs); len(uniqueOrigins) > 0 {
		totalDownstreamToxicHosts = h.hydrateCloudflareDownstreamToxicHosts(r.Context(), access, records, uniqueOrigins)
	}
	h.respondCloudflareEdge(w, r, start, span, access, pq, records, zones, wafRulesets, accessApps, sumRow, totalDownstreamToxicHosts, truncated, invOmissions)
}

func (h *Handler) fetchCloudflareInventory(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	accountID string,
) (zones, wafRulesets, accessApps []CloudflareResourceRef, omissions []querycontract.TruthOmission, truncated bool, err error) {
	var zonesTrunc, wafTrunc, appsTrunc bool
	var bucketOmissions []querycontract.TruthOmission
	zones, zonesTrunc, bucketOmissions, err = h.fetchCloudflareInventoryBucket(ctx, access, accountID, "cloudflare_zone")
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	omissions = append(omissions, bucketOmissions...)
	wafRulesets, wafTrunc, bucketOmissions, err = h.fetchCloudflareInventoryBucket(ctx, access, accountID, "cloudflare_waf_ruleset")
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	omissions = append(omissions, bucketOmissions...)
	accessApps, appsTrunc, bucketOmissions, err = h.fetchCloudflareInventoryBucket(ctx, access, accountID, "cloudflare_access_app")
	if err != nil {
		return nil, nil, nil, nil, false, err
	}
	omissions = append(omissions, bucketOmissions...)
	for _, bucket := range []struct {
		trunc   bool
		section string
		label   string
	}{
		{zonesTrunc, "cloudflare_zones", "Cloudflare zones"},
		{wafTrunc, "cloudflare_waf_rulesets", "Cloudflare WAF rulesets"},
		{appsTrunc, "cloudflare_access_apps", "Cloudflare Access apps"},
	} {
		if bucket.trunc {
			truncated = true
			omissions = append(omissions, querycontract.TruthOmission{
				Section: bucket.section,
				Detail:  bucket.label + " list was capped at 100 items; narrow account_id filter for complete coverage",
				Total:   maxCloudflareInventoryItems,
			})
		}
	}
	return zones, wafRulesets, accessApps, omissions, truncated, nil
}

func (h *Handler) respondCloudflareEdge(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	span interface{ SetAttributes(...attribute.KeyValue) },
	access querycontract.RepositoryAccessFilter,
	pq parsedCloudflareEdgeQuery,
	records []CloudflareDNSRecordPosture,
	zones, wafRulesets, accessApps []CloudflareResourceRef,
	sumRow map[string]any,
	totalDownstreamToxicHosts int,
	truncated bool,
	invOmissions []querycontract.TruthOmission,
) {
	resp := CloudflareEdgeResponse{
		DNSRecords:  records,
		Zones:       zones,
		WAFRulesets: wafRulesets,
		AccessApps:  accessApps,
		Summary: CloudflareEdgeSummary{
			TotalDNSRecords:     intValue(sumRow["total_dns_records"]),
			ProxiedRecords:      intValue(sumRow["proxied_records"]),
			OriginBypassRisks:   intValue(sumRow["origin_bypass_risks"]),
			ProtectedRecords:    intValue(sumRow["protected_records"]),
			ZonesCount:          len(zones),
			WAFRulesetsCount:    len(wafRulesets),
			AccessAppsCount:     len(accessApps),
			DownstreamToxicHost: totalDownstreamToxicHosts,
		},
		Count:     len(records),
		Limit:     pq.Limit,
		Offset:    pq.Offset,
		Truncated: truncated,
		Filters:   pq.Filters,
		Scoped:    access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityEdgeCloudflare,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized Cloudflare DNS, Zone, WAF Ruleset, and Access App CloudResource nodes plus EXPOSED_VIA and ToxicCombinationFinding graphs in Neo4j",
	)
	truth.Truncated = truncated
	var omissions []querycontract.TruthOmission
	if len(records) == 0 && len(zones) == 0 && len(wafRulesets) == 0 && len(accessApps) == 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "cloudflare_edge",
			Detail:  "NOT_OBSERVED: no Cloudflare edge resources observed for query filters (collector absent or zero matching resources)",
			Total:   0,
		})
	}
	omissions = append(omissions, invOmissions...)
	truth.Omissions = omissions
	recordCloudflareEdgeDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Int("eshu.origin_bypass_risks", resp.Summary.OriginBypassRisks),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func decodeCloudflareDNSRows(dnsRows []map[string]any) ([]CloudflareDNSRecordPosture, []string) {
	records := make([]CloudflareDNSRecordPosture, 0, len(dnsRows))
	originUIDs := make([]string, 0, len(dnsRows))
	for _, row := range dnsRows {
		rec := CloudflareDNSRecordPosture{
			UID:                stringValue(row["uid"]),
			ResourceID:         stringValue(row["resource_id"]),
			Name:               stringValue(row["name"]),
			AccountID:          stringValue(row["account_id"]),
			State:              stringValue(row["state"]),
			Proxied:            boolValue(row["proxied"]),
			OriginBypassState:  stringValue(row["origin_bypass_state"]),
			OriginBypassRisk:   boolValue(row["origin_bypass_risk"]),
			OriginBypassReason: stringValue(row["origin_bypass_reason"]),
			MatchedOriginUID:   stringValue(row["matched_origin_uid"]),
		}
		records = append(records, rec)
		if rec.MatchedOriginUID != "" {
			originUIDs = append(originUIDs, rec.MatchedOriginUID)
		}
	}
	return records, originUIDs
}

func (h *Handler) fetchCloudflareInventoryBucket(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	accountID string,
	resourceType string,
) ([]CloudflareResourceRef, bool, []querycontract.TruthOmission, error) {
	cypher, params := buildCloudflareEdgeInventoryTypeQuery(access, accountID, resourceType)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, false, nil, err
	}
	truncated := len(rows) > maxCloudflareInventoryItems
	if truncated {
		rows = rows[:maxCloudflareInventoryItems]
	}
	out := make([]CloudflareResourceRef, 0, len(rows))
	var decodeErrCount int
	var truncatedRulesets int
	for _, row := range rows {
		ref, decodeErrs := decodeCloudflareResourceRefRow(row)
		for _, derr := range decodeErrs {
			decodeErrCount++
			h.warnEnrichmentErr(ctx, routeSecurityEdgeCloudflare, "cloudflare_waf_metadata_decode", derr)
		}
		if ref.RuleSummariesTruncated {
			truncatedRulesets++
		}
		out = append(out, ref)
	}
	var omissions []querycontract.TruthOmission
	if decodeErrCount > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "cloudflare_waf_rulesets",
			Detail:  "malformed stored WAF metadata JSON could not be decoded for one or more rulesets",
			Total:   decodeErrCount,
		})
	}
	if truncatedRulesets > 0 {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "cloudflare_waf_rulesets",
			Detail:  "rule_summaries capped at 64 rules per ruleset; check rule_count for total rules",
			Total:   truncatedRulesets,
		})
	}
	return out, truncated, omissions, nil
}

func (h *Handler) hydrateCloudflareDownstreamToxicHosts(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	records []CloudflareDNSRecordPosture,
	originUIDs []string,
) int {
	candidatesByOrigin := make(map[string]map[string]struct{}, len(originUIDs))
	allCandidates := make(map[string]struct{}, len(originUIDs))
	for _, ouid := range originUIDs {
		candidatesByOrigin[ouid] = map[string]struct{}{ouid: {}}
		allCandidates[ouid] = struct{}{}
	}

	exposedCypher, exposedParams := buildCloudflareOriginExposedHostsQuery(access, originUIDs)
	var exposedRows []map[string]any
	var err error
	if exposedCypher != "" {
		exposedRows, err = h.Neo4j.Run(ctx, exposedCypher, exposedParams)
	}
	if err != nil {
		h.warnEnrichmentErr(ctx, routeSecurityEdgeCloudflare, "exposed_hosts", err)
	} else {
		for _, row := range exposedRows {
			ouid := stringValue(row["origin_uid"])
			huid := stringValue(row["host_uid"])
			if ouid == "" || huid == "" {
				continue
			}
			if m, ok := candidatesByOrigin[ouid]; ok {
				m[huid] = struct{}{}
			}
			allCandidates[huid] = struct{}{}
		}
	}

	candList := make([]string, 0, len(allCandidates))
	for cuid := range allCandidates {
		candList = append(candList, cuid)
	}
	sort.Strings(candList)

	toxicCypher, toxicParams := buildCloudflareToxicHostsQuery(access, candList)
	toxicRows, err := h.Neo4j.Run(ctx, toxicCypher, toxicParams)
	if err != nil {
		h.warnEnrichmentErr(ctx, routeSecurityEdgeCloudflare, "downstream_toxic_hosts", err)
		return 0
	}
	toxicSet := make(map[string]struct{}, len(toxicRows))
	for _, row := range toxicRows {
		if huid := stringValue(row["host_uid"]); huid != "" {
			toxicSet[huid] = struct{}{}
		}
	}

	uniqueDownstream := make(map[string]struct{}, len(toxicSet))
	for i := range records {
		ouid := records[i].MatchedOriginUID
		if ouid == "" {
			continue
		}
		count := 0
		for candUID := range candidatesByOrigin[ouid] {
			if _, isToxic := toxicSet[candUID]; isToxic {
				count++
				uniqueDownstream[candUID] = struct{}{}
			}
		}
		records[i].DownstreamToxicHostCount = count
	}
	return len(uniqueDownstream)
}
