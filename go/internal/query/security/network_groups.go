// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func (h *Handler) listSecurityGroups(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityGroups,
		routeSecurityGroups,
		CapabilitySecurityGroups,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordSecurityGroupsDuration(r.Context(), start, outcome)
		recordSecurityGroupsError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityGroups) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"security group posture query requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityGroups,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityGroups),
		)
		return
	}

	pq, err := parseSecurityGroupsParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordSecurityGroupsDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SecurityGroupsResponse{
			SecurityGroups: []SecurityGroupItem{},
			Count:          0,
			TotalMatched:   0,
			Limit:          pq.Limit,
			Offset:         pq.Offset,
			Pagination:     pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:        pq.Filters,
			Scoped:         true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityGroups,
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

	cypher, params := buildSecurityGroupsListQuery(access, pq)
	sgRows, err := h.Neo4j.Run(r.Context(), cypher, params)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityGroups) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security groups query failed")
		return
	}
	hitFetchCap := len(sgRows) >= maxSecurityGroupsFetchLimit

	sgUIDs := make([]string, 0, len(sgRows))
	for _, row := range sgRows {
		if uid := stringValue(row["uid"]); uid != "" {
			sgUIDs = append(sgUIDs, uid)
		}
	}

	var (
		ruleRows   []map[string]any
		eniRows    []map[string]any
		attachRows []map[string]any
	)
	if len(sgUIDs) > 0 {
		rulesCypher, rulesParams := buildSecurityGroupRulesQuery(access, sgUIDs)
		ruleRows, err = h.Neo4j.Run(r.Context(), rulesCypher, rulesParams)
		if err != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityGroups) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security group rules hydration failed")
			return
		}
		enisCypher, enisParams := buildSecurityGroupENIsQuery(access, sgUIDs)
		eniRows, err = h.Neo4j.Run(r.Context(), enisCypher, enisParams)
		if err != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityGroups) {
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security group ENI hydration failed")
			return
		}
		eniUIDs := make([]string, 0, len(eniRows))
		for _, er := range eniRows {
			if uid := stringValue(er["eni_uid"]); uid != "" {
				eniUIDs = append(eniUIDs, uid)
			}
		}
		if uniqueENIs := dedupSortedNonEmpty(eniUIDs); len(uniqueENIs) > 0 {
			if len(uniqueENIs) > maxSecurityGroupsFetchLimit {
				uniqueENIs = uniqueENIs[:maxSecurityGroupsFetchLimit]
			}
			attachCypher, attachParams := buildSecurityGroupENIAttachmentsQuery(access, uniqueENIs)
			attachRows, err = h.Neo4j.Run(r.Context(), attachCypher, attachParams)
			if err != nil {
				finishErr("query_error")
				if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityGroups) {
					return
				}
				tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security group attachment hydration failed")
				return
			}
		}
	}

	allItems := assembleSecurityGroups(sgRows, ruleRows, eniRows, attachRows, pq.Filters.includeRulesEnabled())
	page, totalMatched, truncated := filterSortAndPaginateSecurityGroups(allItems, pq, hitFetchCap)
	h.hydrateSecurityGroupAccountNames(r.Context(), access, page)
	h.respondSecurityGroups(w, r, start, span, access, pq, page, totalMatched, truncated, hitFetchCap)
}

func (h *Handler) respondSecurityGroups(
	w http.ResponseWriter,
	r *http.Request,
	start time.Time,
	span interface{ SetAttributes(...attribute.KeyValue) },
	access querycontract.RepositoryAccessFilter,
	pq parsedSecurityGroupsQuery,
	page []SecurityGroupItem,
	totalMatched int,
	truncated bool,
	hitFetchCap bool,
) {
	hasMorePages := pq.Offset+len(page) < totalMatched
	nextOff := nextSecurityOffset(pq.Offset, len(page), hasMorePages, maxOffset)
	var pg pagination.Metadata
	if !hitFetchCap {
		pg = pagination.OffsetExact(len(page), pq.Limit, pq.Offset, totalMatched, hasMorePages, "")
	} else {
		pg = pagination.OffsetLowerBound(len(page), pq.Limit, pq.Offset, hasMorePages, "").WithMinTotalCount(totalMatched)
		pg.TotalCountAccuracy = pagination.AccuracyLowerBound
	}
	if nextOff == nil {
		pg.NextArgs = nil
	}
	resp := SecurityGroupsResponse{
		SecurityGroups: page,
		Count:          len(page),
		TotalMatched:   totalMatched,
		Limit:          pq.Limit,
		Offset:         pq.Offset,
		NextOffset:     nextOff,
		Truncated:      truncated,
		Pagination:     pg,
		Filters:        pq.Filters,
		Scoped:         access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityGroups,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized aws_ec2_security_group CloudResource, SecurityGroupRule, CidrBlock/PrefixList, and ENI attachment graphs in Neo4j",
	)
	truth.Truncated = truncated
	var omissions []querycontract.TruthOmission
	if len(page) == 0 && !truncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_groups",
			Detail:  "NOT_OBSERVED: no AWS EC2 security groups matched query filters",
			Total:   0,
		})
	}
	if hitFetchCap {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_groups_fetch_cap",
			Detail:  fmt.Sprintf("security group risk evaluation and ranking was bounded to the first %d groups ordered by (account_id, region, uid); narrow account_id, region, or q filters for complete coverage", maxSecurityGroupsFetchLimit),
			Total:   maxSecurityGroupsFetchLimit,
		})
	}
	truth.Omissions = omissions
	recordSecurityGroupsDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Int("eshu.total_matched", resp.TotalMatched),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func filterSortAndPaginateSecurityGroups(
	allItems []SecurityGroupItem,
	pq parsedSecurityGroupsQuery,
	hitFetchCap bool,
) ([]SecurityGroupItem, int, bool) {
	filtered := make([]SecurityGroupItem, 0, len(allItems))
	for _, it := range allItems {
		if pq.Filters.Risk != "" && !slices.Contains(it.RiskFlags, pq.Filters.Risk) {
			continue
		}
		filtered = append(filtered, it)
	}
	sort.Slice(filtered, func(i, j int) bool {
		if len(filtered[i].RiskFlags) != len(filtered[j].RiskFlags) {
			return len(filtered[i].RiskFlags) > len(filtered[j].RiskFlags)
		}
		if filtered[i].InternetIngressCount != filtered[j].InternetIngressCount {
			return filtered[i].InternetIngressCount > filtered[j].InternetIngressCount
		}
		if filtered[i].AttachedENICount != filtered[j].AttachedENICount {
			return filtered[i].AttachedENICount > filtered[j].AttachedENICount
		}
		return filtered[i].UID < filtered[j].UID
	})
	totalMatched := len(filtered)
	truncated := hitFetchCap
	if pq.Offset >= len(filtered) {
		return []SecurityGroupItem{}, totalMatched, truncated
	}
	window := filtered[pq.Offset:]
	if len(window) > pq.Limit {
		truncated = true
		window = window[:pq.Limit]
	}
	return window, totalMatched, truncated
}

func (h *Handler) hydrateSecurityGroupAccountNames(ctx context.Context, access querycontract.RepositoryAccessFilter, page []SecurityGroupItem) {
	accountIDs := make([]string, 0, len(page))
	for _, it := range page {
		if it.AccountID != "" {
			accountIDs = append(accountIDs, it.AccountID)
		}
	}
	if names := h.hydrateAccountNames(ctx, access, routeSecurityGroups, accountIDs); len(names) > 0 {
		for i := range page {
			if page[i].AccountName == "" && page[i].AccountID != "" {
				page[i].AccountName = names[page[i].AccountID]
			}
		}
	}
}

func indexSecurityGroupRules(ruleRows []map[string]any, capHint int) map[string][]SecurityGroupRuleSummary {
	rulesBySG := make(map[string][]SecurityGroupRuleSummary, capHint)
	for _, row := range ruleRows {
		sgUID := stringValue(row["sg_uid"])
		if sgUID == "" {
			continue
		}
		dir := strings.ToLower(stringValue(row["direction"]))
		if dir == "" {
			if strings.EqualFold(stringValue(row["rel_type"]), "ALLOWS_EGRESS") {
				dir = "egress"
			} else {
				dir = "ingress"
			}
		}
		cidr := stringValue(row["cidr"])
		prefixList := stringValue(row["prefix_list_id"])
		endpointUID := stringValue(row["endpoint_uid"])
		endpointResID := stringValue(row["endpoint_resource_id"])
		endpointLabels := stringSliceValue(row["endpoint_labels"])

		endpointType := ""
		for _, l := range endpointLabels {
			switch l {
			case "CidrBlock":
				endpointType = "cidr_block"
			case "PrefixList":
				endpointType = "prefix_list"
			case "CloudResource":
				endpointType = "security_group"
			}
		}
		if endpointType == "" {
			endpointType = "cidr_block"
			if cidr == "" && prefixList != "" {
				endpointType = "prefix_list"
			} else if cidr == "" {
				endpointType = "security_group"
			}
		}
		var endpoint string
		switch endpointType {
		case "cidr_block":
			endpoint = querycontract.RedactCIDR(cidr)
		case "prefix_list":
			endpoint = prefixList
			if endpoint == "" {
				endpoint = endpointResID
			}
		default:
			endpoint = endpointResID
			if endpoint == "" {
				endpoint = endpointUID
			}
		}
		isInternet := boolValue(row["rule_is_internet"]) || boolValue(row["cidr_is_internet"]) ||
			cidr == "0.0.0.0/0" || cidr == "::/0"

		rulesBySG[sgUID] = append(rulesBySG[sgUID], SecurityGroupRuleSummary{
			RuleUID:      stringValue(row["rule_uid"]),
			Direction:    dir,
			IPProtocol:   strings.ToLower(stringValue(row["ip_protocol"])),
			FromPort:     optIntValue(row["from_port"]),
			ToPort:       optIntValue(row["to_port"]),
			SourceKind:   stringValue(row["source_kind"]),
			Endpoint:     endpoint,
			EndpointType: endpointType,
			IsInternet:   isInternet,
		})
	}
	return rulesBySG
}

func indexSecurityGroupAttachments(eniRows, attachRows []map[string]any, capHint int) map[string][]SecurityGroupAttachment {
	attachedResByENI := make(map[string]map[string]any, len(attachRows))
	for _, row := range attachRows {
		if eniUID := stringValue(row["eni_uid"]); eniUID != "" {
			if _, exists := attachedResByENI[eniUID]; !exists {
				attachedResByENI[eniUID] = row
			}
		}
	}
	enisBySG := make(map[string][]SecurityGroupAttachment, capHint)
	for _, row := range eniRows {
		sgUID := stringValue(row["sg_uid"])
		eniUID := stringValue(row["eni_uid"])
		if sgUID == "" || eniUID == "" {
			continue
		}
		att := SecurityGroupAttachment{
			ENIUID: eniUID,
			ENIID:  stringValue(row["eni_id"]),
		}
		if res := attachedResByENI[eniUID]; res != nil {
			att.ResourceUID = stringValue(res["resource_uid"])
			att.ResourceID = stringValue(res["resource_id"])
			att.ResourceType = stringValue(res["resource_type"])
			att.ResourceName = stringValue(res["resource_name"])
		}
		enisBySG[sgUID] = append(enisBySG[sgUID], att)
	}
	return enisBySG
}

func assembleSecurityGroups(
	sgRows, ruleRows, eniRows, attachRows []map[string]any,
	includeRules bool,
) []SecurityGroupItem {
	rulesBySG := indexSecurityGroupRules(ruleRows, len(sgRows))
	enisBySG := indexSecurityGroupAttachments(eniRows, attachRows, len(sgRows))

	out := make([]SecurityGroupItem, 0, len(sgRows))
	for _, row := range sgRows {
		uid := stringValue(row["uid"])
		if uid == "" {
			continue
		}
		var ingressRules, egressRules []SecurityGroupRuleSummary
		riskSet := make(map[string]struct{}, 5)
		internetIngress := 0
		internetEgress := 0

		for _, rule := range rulesBySG[uid] {
			if rule.Direction == "egress" {
				egressRules = append(egressRules, rule)
				if rule.IsInternet {
					internetEgress++
					if isAllTrafficRule(rule) {
						riskSet["public_all_egress"] = struct{}{}
					}
				}
			} else {
				ingressRules = append(ingressRules, rule)
				if rule.IsInternet {
					internetIngress++
					if ruleCoversPort(rule, 22) {
						riskSet["ssh"] = struct{}{}
					}
					if ruleCoversAnyDBPort(rule) {
						riskSet["db_ports"] = struct{}{}
					}
					if ruleAllowsNonWebPort(rule) {
						riskSet["public_non_web"] = struct{}{}
					}
				}
			}
		}

		attachments := enisBySG[uid]
		if len(attachments) == 0 {
			riskSet["unused"] = struct{}{}
			attachments = []SecurityGroupAttachment{}
		}
		attachedENICount := len(attachments)
		if len(attachments) > maxAttachmentsPerGroup {
			attachments = attachments[:maxAttachmentsPerGroup]
		}

		riskFlags := make([]string, 0, len(riskSet))
		for flag := range riskSet {
			riskFlags = append(riskFlags, flag)
		}
		sort.Strings(riskFlags)

		item := SecurityGroupItem{
			UID:                  uid,
			ARN:                  stringValue(row["arn"]),
			ResourceID:           stringValue(row["resource_id"]),
			Name:                 stringValue(row["name"]),
			AccountID:            stringValue(row["account_id"]),
			Region:               stringValue(row["region"]),
			RiskFlags:            riskFlags,
			IngressRuleCount:     len(ingressRules),
			EgressRuleCount:      len(egressRules),
			InternetIngressCount: internetIngress,
			InternetEgressCount:  internetEgress,
			AttachedENICount:     attachedENICount,
			Attachments:          attachments,
		}
		if includeRules {
			if len(ingressRules) > maxRulesPerGroup {
				ingressRules = ingressRules[:maxRulesPerGroup]
			}
			if len(egressRules) > maxRulesPerGroup {
				egressRules = egressRules[:maxRulesPerGroup]
			}
			if ingressRules == nil {
				ingressRules = []SecurityGroupRuleSummary{}
			}
			if egressRules == nil {
				egressRules = []SecurityGroupRuleSummary{}
			}
			item.IngressRules = ingressRules
			item.EgressRules = egressRules
		}
		out = append(out, item)
	}
	return out
}
