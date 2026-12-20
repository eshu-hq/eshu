// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// listSecurityGroupRules serves GET /api/v0/cloud/security-groups/rules,
// reusing the security.network.security_groups capability and the existing
// eshu_dp_query_security_groups_* telemetry.
func (h *Handler) listSecurityGroupRules(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer, r, telemetry.SpanQuerySecurityGroups, routeSGRules, CapabilitySecurityGroups,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordSecurityGroupsDuration(r.Context(), start, outcome)
		recordSecurityGroupsError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityGroups) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(w, r, http.StatusNotImplemented,
			"security group rules query requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability, CapabilitySecurityGroups,
			h.profile(), querycontract.RequiredProfile(CapabilitySecurityGroups))
		return
	}

	pq, err := parseSGRulesParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordSecurityGroupsDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := SGRulesResponse{
			Rules: []SGRuleItem{}, Count: 0, TotalMatched: 0,
			Limit: pq.Limit, Offset: pq.Offset,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters, Scoped: true,
		}
		truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilitySecurityGroups,
			querycontract.TruthBasisNoBackendRead, querycontract.ReasonEmptyGrantNoBackendRead)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || h.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	run := func(cypher string, params map[string]any, stage string) ([]map[string]any, bool) {
		rows, qerr := h.Neo4j.Run(r.Context(), cypher, params)
		if qerr != nil {
			finishErr("query_error")
			if tracing.WriteGraphReadError(w, r, qerr, CapabilitySecurityGroups) {
				return nil, false
			}
			tracing.WriteServerFailure(w, r, qerr, http.StatusInternalServerError, stage+" failed")
			return nil, false
		}
		return rows, true
	}

	listCypher, listParams := buildSGRulesSGListQuery(access, pq)
	sgRows, ok := run(listCypher, listParams, "security group rules list query")
	if !ok {
		return
	}
	hitFetchCap := len(sgRows) >= maxSecurityGroupsFetchLimit
	sgUIDs := make([]string, 0, len(sgRows))
	for _, row := range sgRows {
		if uid := stringValue(row["uid"]); uid != "" {
			sgUIDs = append(sgUIDs, uid)
		}
	}

	var ruleRows, vpcRows, eniRows []map[string]any
	if len(sgUIDs) > 0 {
		c, p := buildSecurityGroupRulesQuery(access, sgUIDs)
		if ruleRows, ok = run(c, p, "security group rules hydration"); !ok {
			return
		}
		c, p = buildSGVPCQuery(access, sgUIDs)
		if vpcRows, ok = run(c, p, "security group VPC hydration"); !ok {
			return
		}
		c, p = buildSGENICountQuery(access, sgUIDs)
		if eniRows, ok = run(c, p, "security group ENI count hydration"); !ok {
			return
		}
	}

	all := filterSGRules(decodeSGRules(sgRows, ruleRows, vpcRows, eniRows), pq)
	page, totalMatched, scanTruncated, pageTruncated := paginateSGRules(all, pq, hitFetchCap)
	truncated := scanTruncated || pageTruncated

	hasMore := pageTruncated
	nextOff := nextSecurityOffset(pq.Offset, len(page), hasMore, maxOffset)
	var pg pagination.Metadata
	if !scanTruncated {
		pg = pagination.OffsetExact(len(page), pq.Limit, pq.Offset, totalMatched, hasMore, "")
	} else {
		pg = pagination.OffsetLowerBound(len(page), pq.Limit, pq.Offset, hasMore, "").WithMinTotalCount(totalMatched)
		pg.TotalCountAccuracy = pagination.AccuracyLowerBound
	}
	if nextOff == nil {
		pg.NextArgs = nil
	}
	resp := SGRulesResponse{
		Rules: page, Count: len(page), TotalMatched: totalMatched,
		Limit: pq.Limit, Offset: pq.Offset, NextOffset: nextOff,
		Truncated: truncated, Pagination: pg, Filters: pq.Filters, Scoped: access.Scoped(),
	}
	if nextOff != nil {
		resp.NextCursor = strconv.Itoa(*nextOff)
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilitySecurityGroups,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized aws_ec2_security_group CloudResource, SecurityGroupRule, and peer endpoint graphs in Neo4j")
	truth.Truncated = truncated
	var omissions []querycontract.TruthOmission
	if len(page) == 0 && !truncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_group_rules",
			Detail:  "NOT_OBSERVED: no security group rules matched query filters",
			Total:   0,
		})
	}
	if scanTruncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_group_rules_fetch_cap",
			Detail:  fmt.Sprintf("security group rule evaluation was bounded to the first %d groups ordered by (account_id, region, uid); narrow filters for complete coverage", maxSecurityGroupsFetchLimit),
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
