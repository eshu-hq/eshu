// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const remediationTimeout = 5 * time.Second

// RemediationScoreBreakdown exposes transparent additive risk-reduction score components.
type RemediationScoreBreakdown struct {
	CodeImpactScore   int `json:"code_impact_score"`
	CloudFindingScore int `json:"cloud_finding_score"`
	ToxicHostScore    int `json:"toxic_host_score"`
	ExploitBonus      int `json:"exploit_bonus"`
	FixReadyBonus     int `json:"fix_ready_bonus"`
	CrossDomainBonus  int `json:"cross_domain_bonus"`
}

// RemediationAction represents one deterministically ranked concrete remediation action.
type RemediationAction struct {
	Rank                  int                       `json:"rank"`
	ActionID              string                    `json:"action_id"`
	Category              string                    `json:"category"`
	Title                 string                    `json:"title"`
	RecommendedFix        string                    `json:"recommended_fix,omitempty"`
	Score                 int                       `json:"score"`
	ScoreBreakdown        RemediationScoreBreakdown `json:"score_breakdown"`
	AffectedCodeRepos     int                       `json:"affected_code_repos"`
	AffectedCloudFindings int                       `json:"affected_cloud_findings"`
	AffectedToxicHosts    int                       `json:"affected_toxic_hosts"`
	EvidenceHandles       []string                  `json:"evidence_handles"`
}

// TopRemediationActionsResponse is the data payload returned by
// GET /api/v0/security/remediation/top-actions.
type TopRemediationActionsResponse struct {
	Actions         []RemediationAction    `json:"actions"`
	Count           int                    `json:"count"`
	TotalCandidates int                    `json:"total_candidates"`
	Limit           int                    `json:"limit"`
	Offset          int                    `json:"offset"`
	NextOffset      *int                   `json:"next_offset"`
	Truncated       bool                   `json:"truncated,omitempty"`
	Pagination      pagination.Metadata    `json:"pagination"`
	Filters         SecurityPostureFilters `json:"filters"`
	Scoped          bool                   `json:"scoped,omitempty"`
}

func (h *Handler) getTopRemediationActions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityRemediationTopActions,
		routeSecurityRemediationTopActions,
		CapabilitySecurityRemediationTopActions,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordRemediationDuration(r.Context(), start, outcome)
		recordRemediationError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityRemediationTopActions) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"top remediation ranking requires authoritative graph and supply-chain truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityRemediationTopActions,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityRemediationTopActions),
		)
		return
	}

	pq, err := parseRemediationQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordRemediationDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := TopRemediationActionsResponse{
			Actions:    []RemediationAction{},
			Limit:      pq.Limit,
			Offset:     pq.Offset,
			Pagination: pagination.OffsetExact(0, pq.Limit, pq.Offset, 0, false, ""),
			Filters:    pq.Filters,
			Scoped:     true,
		}
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityRemediationTopActions,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || (h.Neo4j == nil && h.ImpactFindings == nil && h.Content == nil) {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "remediation ranking backends are unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), remediationTimeout)
	defer cancel()

	resp, omissions, err := h.executeTopRemediationActions(ctx, access, pq)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityRemediationTopActions) {
			return
		}
		if isSupportsUnavailableError(err) {
			w.Header().Set("Retry-After", "30")
			querycontract.WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"remediation ranking is unavailable: the supply-chain supports read model is not ready; retry after backfill completes",
				querycontract.ErrorCodeBackendUnavailable,
				CapabilitySecurityRemediationTopActions,
				h.profile(),
				querycontract.RequiredProfile(CapabilitySecurityRemediationTopActions),
			)
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "remediation ranking query failed")
		return
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityRemediationTopActions,
		querycontract.TruthBasisAuthoritativeGraph,
		"ranked deterministically across supply-chain impact findings, Neo4j CloudSecurityFinding/ToxicCombinationFinding nodes, and hardcoded secret candidates",
	)
	truth.Truncated = resp.Truncated
	truth.Omissions = omissions

	recordRemediationDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.actions_count", resp.Count),
		attribute.Int("eshu.candidates_total", resp.TotalCandidates),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served top remediation actions",
			"count", resp.Count,
			"candidates", resp.TotalCandidates,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

type remediationFanoutState struct {
	mu         sync.Mutex
	omissions  []querycontract.TruthOmission
	fatalErr   error
	codeRows   []impact.FindingRow
	cloudRows  []map[string]any
	edgeRows   []map[string]any
	toxicRows  []map[string]any
	secretRows []codequery.HardcodedSecretFindingRow
}

func (s *remediationFanoutState) recordFatal(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.fatalErr == nil {
		s.fatalErr = err
	}
	s.mu.Unlock()
}

func (s *remediationFanoutState) addOmission(section, detail string) {
	s.mu.Lock()
	s.omissions = append(s.omissions, querycontract.TruthOmission{Section: section, Detail: detail})
	s.mu.Unlock()
}

func (h *Handler) executeTopRemediationActions(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	pq parsedRemediationQuery,
) (TopRemediationActionsResponse, []querycontract.TruthOmission, error) {
	state := &remediationFanoutState{}
	if pq.Filters.AccountID != "" {
		state.addOmission("account_id_scope", "account_id filters cloud_findings and toxic_hosts; repository-level supply-chain and secret candidates reflect caller repository scope")
	}
	var wg sync.WaitGroup
	h.launchRemediationCodeAndSecrets(ctx, &wg, state, access, pq)
	h.launchRemediationGraphReads(ctx, &wg, state, access, pq)
	wg.Wait()
	if state.fatalErr != nil {
		return TopRemediationActionsResponse{}, nil, state.fatalErr
	}

	ranked := rankRemediationActions(state.codeRows, state.cloudRows, state.edgeRows, state.toxicRows, state.secretRows)
	totalCandidates := len(ranked)
	var page []RemediationAction
	truncated := false
	if pq.Offset >= totalCandidates {
		page = []RemediationAction{}
	} else {
		window := ranked[pq.Offset:]
		if len(window) > pq.Limit {
			truncated = true
			window = window[:pq.Limit]
		}
		page = make([]RemediationAction, len(window))
		copy(page, window)
	}
	for i := range page {
		page[i].Rank = pq.Offset + i + 1
	}

	nextOff := nextSecurityOffset(pq.Offset, len(page), truncated, MaxRemediationOffset)
	pg := pagination.OffsetExact(len(page), pq.Limit, pq.Offset, totalCandidates, truncated, "")
	if nextOff == nil {
		pg.NextArgs = nil
	}

	sortTruthOmissions(state.omissions)
	return TopRemediationActionsResponse{
		Actions:         page,
		Count:           len(page),
		TotalCandidates: totalCandidates,
		Limit:           pq.Limit,
		Offset:          pq.Offset,
		NextOffset:      nextOff,
		Truncated:       truncated,
		Pagination:      pg,
		Filters:         pq.Filters,
		Scoped:          access.Scoped(),
	}, state.omissions, nil
}

func (h *Handler) launchRemediationCodeAndSecrets(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *remediationFanoutState,
	access querycontract.RepositoryAccessFilter,
	pq parsedRemediationQuery,
) {
	if h.ImpactFindings != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := impact.FindingFilter{
				Environment: pq.Filters.Environment,
				Limit:       remediationMaxCodeFindings,
				Sort:        "priority_score_desc",
			}
			if access.Scoped() {
				f.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
				f.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
			}
			rows, err := h.ImpactFindings.ListSupplyChainImpactFindings(ctx, f)
			if err != nil {
				if isSupportsUnavailableError(err) {
					state.recordFatal(err)
					return
				}
				state.addOmission("code_supply_chain", "supply-chain impact findings read failed")
				return
			}
			if len(rows) == remediationMaxCodeFindings {
				state.addOmission("code_supply_chain", fmt.Sprintf("code supply-chain candidates capped at top %d findings by priority score", remediationMaxCodeFindings))
			}
			state.mu.Lock()
			state.codeRows = rows
			state.mu.Unlock()
		}()
	} else {
		state.addOmission("code_supply_chain", "supply-chain impact findings store is not configured")
	}

	if inv, ok := h.Content.(codequery.HardcodedSecretInvestigator); ok && h.Content != nil {
		allowedRepoIDs, blocked := hardcodedSecretGrantScope(access)
		if !blocked {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := codequery.HardcodedSecretInvestigationRequest{
					Limit:                remediationMaxSecretSample + 1,
					AllowedRepositoryIDs: allowedRepoIDs,
				}
				rows, err := inv.InvestigateHardcodedSecrets(ctx, req)
				if err != nil {
					state.addOmission("hardcoded_secrets", "hardcoded secret candidate read failed")
					return
				}
				if len(rows) > remediationMaxSecretSample {
					rows = rows[:remediationMaxSecretSample]
					state.addOmission("hardcoded_secrets", fmt.Sprintf("hardcoded secret candidates capped at top %d findings", remediationMaxSecretSample))
				}
				state.mu.Lock()
				state.secretRows = rows
				state.mu.Unlock()
			}()
		}
	} else {
		state.addOmission("hardcoded_secrets", "hardcoded secret investigator store is not configured")
	}
}

func (h *Handler) launchRemediationGraphReads(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *remediationFanoutState,
	access querycontract.RepositoryAccessFilter,
	pq parsedRemediationQuery,
) {
	if h.Neo4j == nil {
		state.addOmission("cloud_findings", "graph backend is not configured")
		state.addOmission("toxic_hosts", "graph backend is not configured")
		return
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		cypher, params := buildRemediationCloudFindingsQuery(access, pq.Filters.AccountID)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			state.recordFatal(err)
			return
		}
		var cveUIDs []string
		for _, row := range rows {
			if extractFindingCVEID(row) != "" {
				if uid := stringValue(row["uid"]); uid != "" {
					cveUIDs = append(cveUIDs, uid)
				}
			}
		}
		var edges []map[string]any
		if len(cveUIDs) > 0 {
			if len(cveUIDs) > 100 {
				cveUIDs = cveUIDs[:100]
				state.addOmission("cloud_finding_resources", "CVE AFFECTS hydration capped at top 100 findings; cross-domain overlap beyond the cap was not evaluated")
			}
			eRows, eErr := h.Neo4j.Run(ctx, cloudSecurityFindingAffectedResourcesCypher, map[string]any{
				"finding_uids": cveUIDs,
			})
			if eErr != nil {
				state.addOmission("cloud_finding_resources", "AFFECTS resource hydration for CVE findings failed")
			} else {
				edges = eRows
			}
		}
		state.mu.Lock()
		state.cloudRows = rows
		state.edgeRows = edges
		state.mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cypher, params := buildRemediationToxicFindingsQuery(access, pq.Filters.AccountID, pq.Filters.Environment)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			state.recordFatal(err)
			return
		}
		state.mu.Lock()
		state.toxicRows = rows
		state.mu.Unlock()
	}()
}
