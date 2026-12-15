// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SecurityPostureFilters echoes validated query parameters for GET /api/v0/security/posture.
type SecurityPostureFilters struct {
	AccountID   string `json:"account_id,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// PostureCodeSupplyChain summarizes active code supply-chain vulnerability impact.
type PostureCodeSupplyChain struct {
	TotalFindings    int            `json:"total_findings"`
	AffectedFindings int            `json:"affected_findings"`
	AffectedRepos    int            `json:"affected_repos"`
	AffectedPackages int            `json:"affected_packages"`
	BySeverity       map[string]int `json:"by_severity"`
	ByPriorityBucket map[string]int `json:"by_priority_bucket,omitempty"`
	Available        bool           `json:"available"`
}

// PostureCloudFindings summarizes active materialized :CloudSecurityFinding nodes.
type PostureCloudFindings struct {
	TotalFindings    int            `json:"total_findings"`
	BySourceService  map[string]int `json:"by_source_service"`
	BySeverity       map[string]int `json:"by_severity"`
	ExploitAvailable int            `json:"exploit_available"`
	FixAvailable     int            `json:"fix_available"`
	CrossToolDeduped int            `json:"cross_tool_deduped"`
	Available        bool           `json:"available"`
}

// PostureToxicHosts summarizes active materialized :ToxicCombinationFinding hosts.
type PostureToxicHosts struct {
	TotalFindings int            `json:"total_findings"`
	UniqueHosts   int            `json:"unique_hosts"`
	BySeverity    map[string]int `json:"by_severity"`
	Available     bool           `json:"available"`
}

// PostureHardcodedSecrets summarizes bounded hardcoded secret candidates in code content.
type PostureHardcodedSecrets struct {
	CandidateCount int            `json:"candidate_count"`
	Truncated      bool           `json:"truncated,omitempty"`
	ByKind         map[string]int `json:"by_kind,omitempty"`
	BySeverity     map[string]int `json:"by_severity,omitempty"`
	Available      bool           `json:"available"`
}

// PostureCollectorReadiness summarizes aggregate collector fleet readiness without exposing instance IDs.
type PostureCollectorReadiness struct {
	Total            int  `json:"total"`
	Live             int  `json:"live"`
	ZeroObservations int  `json:"zero_observations"`
	Degraded         int  `json:"degraded"`
	Disabled         int  `json:"disabled"`
	Available        bool `json:"available"`
}

// PostureCorrelationCoverage reports honest observed coverage percentages (nil when denominator or store is absent).
type PostureCorrelationCoverage struct {
	OCILabeledPct        *float64       `json:"oci_labeled_pct"`
	SBOMCoveragePct      *float64       `json:"sbom_coverage_pct"`
	K8sWorkloadLinkedPct *float64       `json:"k8s_workload_linked_pct"`
	IaCOwnedPct          *float64       `json:"iac_owned_pct"`
	DependabotMatchedPct *float64       `json:"dependabot_matched_pct"`
	ObservedCounts       map[string]int `json:"observed_counts,omitempty"`
}

// SecurityPostureResponse is the data payload returned by GET /api/v0/security/posture.
type SecurityPostureResponse struct {
	CodeSupplyChain     PostureCodeSupplyChain     `json:"code_supply_chain"`
	CloudFindings       PostureCloudFindings       `json:"cloud_findings"`
	ToxicHosts          PostureToxicHosts          `json:"toxic_hosts"`
	HardcodedSecrets    PostureHardcodedSecrets    `json:"hardcoded_secrets"`
	CollectorReadiness  PostureCollectorReadiness  `json:"collector_readiness"`
	CorrelationCoverage PostureCorrelationCoverage `json:"correlation_coverage"`
	Filters             SecurityPostureFilters     `json:"filters"`
	Scoped              bool                       `json:"scoped,omitempty"`
}

func emptyPostureResponse(filters SecurityPostureFilters, scoped bool) SecurityPostureResponse {
	return SecurityPostureResponse{
		CodeSupplyChain: PostureCodeSupplyChain{BySeverity: map[string]int{}},
		CloudFindings:   PostureCloudFindings{BySourceService: map[string]int{}, BySeverity: map[string]int{}},
		ToxicHosts:      PostureToxicHosts{BySeverity: map[string]int{}},
		Filters:         filters,
		Scoped:          scoped,
	}
}

func (h *Handler) getSecurityPosture(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityPosture,
		routeSecurityPosture,
		CapabilitySecurityPostureSummary,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordPostureDuration(r.Context(), start, outcome)
		recordPostureError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityPostureSummary) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"composite security posture requires authoritative graph and supply-chain truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityPostureSummary,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityPostureSummary),
		)
		return
	}

	pq, err := parsePostureQueryParams(r)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordPostureDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := emptyPostureResponse(pq.Filters, true)
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityPostureSummary,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || (h.Neo4j == nil && h.ImpactAggregates == nil && h.Content == nil && h.CollectorReadiness == nil) {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "security posture backends are unavailable")
		return
	}

	budget := h.postureBudget()
	effective := effectivePostureBudget(r.Context(), budget)
	// WithTimeout keeps an earlier parent deadline: the tighter limit wins.
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	span.SetAttributes(attribute.Int64("eshu.posture_budget_ms", effective.Milliseconds()))

	resp, omissions, err := h.executeSecurityPosture(ctx, access, pq.Filters, effective)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityPostureSummary) {
			return
		}
		if isSupportsUnavailableError(err) {
			w.Header().Set("Retry-After", "30")
			querycontract.WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"security posture is unavailable: the supply-chain supports read model is not ready; retry after backfill completes",
				querycontract.ErrorCodeBackendUnavailable,
				CapabilitySecurityPostureSummary,
				h.profile(),
				querycontract.RequiredProfile(CapabilitySecurityPostureSummary),
			)
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "security posture query failed")
		return
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityPostureSummary,
		querycontract.TruthBasisAuthoritativeGraph,
		"composed across Neo4j CloudSecurityFinding/ToxicCombinationFinding graphs, supply-chain aggregates, hardcoded secret side table, and collector readiness",
	)
	truth.Omissions = omissions

	recordPostureDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.cloud_findings_total", resp.CloudFindings.TotalFindings),
		attribute.Int("eshu.toxic_hosts_unique", resp.ToxicHosts.UniqueHosts),
		attribute.Int("eshu.code_affected_findings", resp.CodeSupplyChain.AffectedFindings),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served composite security posture",
			"cloud_findings", resp.CloudFindings.TotalFindings,
			"toxic_hosts", resp.ToxicHosts.UniqueHosts,
			"code_affected", resp.CodeSupplyChain.AffectedFindings,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func isSupportsUnavailableError(err error) bool {
	return errors.Is(err, impact.ErrFindingSupportsUnavailable) ||
		errors.Is(err, impact.ErrAggregateReadModelUnavailable) ||
		errors.Is(err, advisory.ErrEvidenceSupportsUnavailable)
}
