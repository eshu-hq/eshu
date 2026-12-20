// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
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
			Limit:      pq.Limit,
			Pagination: pagination.CursorExact(0, pq.Limit, 0, pq.Cursor != nil, false, nil, ""),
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
		c, p := buildSecurityGroupRulesQueryForDirection(access, sgUIDs, pq.Filters.Direction)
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

	hitRuleCap := len(ruleRows) >= maxSecurityGroupSecondaryFetchLimit
	hitVPCCap := len(vpcRows) >= maxSecurityGroupSecondaryFetchLimit
	hitENICap := len(eniRows) >= maxSecurityGroupSecondaryFetchLimit
	hitAnyFetchCap := hitFetchCap || hitRuleCap || hitVPCCap || hitENICap

	all := filterSGRules(decodeSGRules(sgRows, ruleRows, vpcRows, eniRows), pq)
	page, totalMatched, scanTruncated, pageTruncated := paginateSGRules(all, pq, hitAnyFetchCap)
	truncated := scanTruncated || pageTruncated

	nextCursor, pg, encErr := sgRulesPagination(page, pq, totalMatched, scanTruncated, pageTruncated)
	if encErr != nil {
		finishErr("query_error")
		tracing.WriteServerFailure(w, r, encErr, http.StatusInternalServerError, "encode pagination cursor failed")
		return
	}
	resp := SGRulesResponse{
		Rules: page, Count: len(page), TotalMatched: totalMatched,
		Limit: pq.Limit, NextCursor: nextCursor,
		Truncated: truncated, Pagination: pg, Filters: pq.Filters, Scoped: access.Scoped(),
	}
	truth := querycontract.BuildTruthEnvelope(h.profile(), CapabilitySecurityGroups,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated from materialized aws_ec2_security_group CloudResource, SecurityGroupRule, and peer endpoint graphs in Neo4j")
	truth.Truncated = truncated
	truth.Omissions = sgRuleTruthOmissions(len(page), truncated, hitFetchCap, hitRuleCap, hitVPCCap, hitENICap)
	recordSecurityGroupsDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.result_count", resp.Count),
		attribute.Int("eshu.total_matched", resp.TotalMatched),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

// sgRulesPagination encodes the keyset continuation for the page's last item
// and builds the matching pagination metadata.
func sgRulesPagination(page []SGRuleItem, pq parsedSGRulesQuery, totalMatched int, scanTruncated, pageTruncated bool) (string, pagination.Metadata, error) {
	hasMore := pageTruncated
	nextCursor := ""
	var nextArgs map[string]any
	if hasMore && len(page) > 0 {
		last := page[len(page)-1]
		token, err := encodeSGRuleCursor(pq.Filters, sgRuleKeyset{
			SecurityGroupUID: last.SecurityGroupUID, Direction: last.Direction, RuleUID: last.RuleUID,
		})
		if err != nil {
			return "", pagination.Metadata{}, err
		}
		nextCursor = token
		nextArgs = map[string]any{"cursor": token}
	}
	if !scanTruncated {
		return nextCursor, pagination.CursorExact(len(page), pq.Limit, totalMatched, pq.Cursor != nil, hasMore, nextArgs, ""), nil
	}
	pg := pagination.CursorLowerBoundScan(len(page), pq.Limit, pq.Cursor != nil, hasMore, hasMore, nextArgs, "").WithMinTotalCount(totalMatched)
	pg.TotalCountAccuracy = pagination.AccuracyLowerBound
	return nextCursor, pg, nil
}

// sgRuleTruthOmissions records empty results and every bounded-fetch stage
// that could hide matching security-group rules from the caller.
func sgRuleTruthOmissions(pageLen int, truncated, hitFetchCap, hitRuleCap, hitVPCCap, hitENICap bool) []querycontract.TruthOmission {
	var omissions []querycontract.TruthOmission
	if pageLen == 0 && !truncated {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_group_rules",
			Detail:  "NOT_OBSERVED: no security group rules matched query filters",
			Total:   0,
		})
	}
	if hitFetchCap {
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_group_rules_fetch_cap",
			Detail:  fmt.Sprintf("security group rule evaluation was bounded to the first %d groups ordered by (account_id, region, uid); narrow filters for complete coverage", maxSecurityGroupsFetchLimit),
			Total:   maxSecurityGroupsFetchLimit,
		})
	}
	if hitRuleCap || hitVPCCap || hitENICap {
		var stages []string
		if hitRuleCap {
			stages = append(stages, "security group rules hydration")
		}
		if hitVPCCap {
			stages = append(stages, "security group VPC hydration")
		}
		if hitENICap {
			stages = append(stages, "security group ENI count hydration")
		}
		omissions = append(omissions, querycontract.TruthOmission{
			Section: "security_group_rules_secondary_fetch_cap",
			Detail:  fmt.Sprintf("security group rule evaluation hit the %d-row secondary fetch cap in stage(s): %s; narrow filters for complete coverage", maxSecurityGroupSecondaryFetchLimit, strings.Join(stages, ", ")),
			Total:   maxSecurityGroupSecondaryFetchLimit,
		})
	}
	return omissions
}

const (
	sgRuleCursorVersion   = 1
	sgRuleCursorMaxLength = 4096
)

var errBadSGRuleCursor = errors.New("cursor is invalid or does not match query filters; restart paging without it")

type sgRuleKeyset struct {
	SecurityGroupUID string
	Direction        string
	RuleUID          string
}

type sgRuleCursor struct {
	Version          int    `json:"v"`
	FilterDigest     string `json:"f"`
	SecurityGroupUID string `json:"sg"`
	Direction        string `json:"d"`
	RuleUID          string `json:"r"`
}

func sgRuleFilterDigest(f SGRulesFilters) string {
	boolStr := func(b *bool) string {
		if b == nil {
			return ""
		}
		return fmt.Sprint(*b)
	}
	portStr := ""
	if f.Port != nil {
		portStr = fmt.Sprint(*f.Port)
	}
	parts := []string{
		f.AccountID, f.Region, f.VPCID, f.SecurityGroupID, f.SecurityGroupName,
		f.Direction, f.Protocol, portStr, f.PeerKind, boolStr(f.PublicOnly), boolStr(f.IsPublic),
		f.ExposureClass, f.CIDRScope,
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

func encodeSGRuleCursor(f SGRulesFilters, k sgRuleKeyset) (string, error) {
	raw, err := json.Marshal(sgRuleCursor{
		Version: sgRuleCursorVersion, FilterDigest: sgRuleFilterDigest(f),
		SecurityGroupUID: k.SecurityGroupUID, Direction: k.Direction, RuleUID: k.RuleUID,
	})
	if err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if len(token) > sgRuleCursorMaxLength {
		return "", fmt.Errorf("encoded cursor length %d exceeds bound %d", len(token), sgRuleCursorMaxLength)
	}
	return token, nil
}

func decodeSGRuleCursor(token string, f SGRulesFilters) (*sgRuleKeyset, error) {
	if token == "" || len(token) > sgRuleCursorMaxLength {
		return nil, errBadSGRuleCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "="))
	if err != nil {
		return nil, errBadSGRuleCursor
	}
	var c sgRuleCursor
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, errBadSGRuleCursor
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errBadSGRuleCursor
	}
	if c.Version != sgRuleCursorVersion || c.SecurityGroupUID == "" || c.RuleUID == "" ||
		(c.Direction != "ingress" && c.Direction != "egress") ||
		c.FilterDigest != sgRuleFilterDigest(f) {
		return nil, errBadSGRuleCursor
	}
	return &sgRuleKeyset{SecurityGroupUID: c.SecurityGroupUID, Direction: c.Direction, RuleUID: c.RuleUID}, nil
}

// sgRuleAfterCursor reports whether item sorts strictly after the cursor key
// in the deterministic (security_group_uid, direction, rule_uid) order.
func sgRuleAfterCursor(item SGRuleItem, k *sgRuleKeyset) bool {
	if item.SecurityGroupUID != k.SecurityGroupUID {
		return item.SecurityGroupUID > k.SecurityGroupUID
	}
	if item.Direction != k.Direction {
		return item.Direction > k.Direction
	}
	return item.RuleUID > k.RuleUID
}
