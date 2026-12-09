// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const cveCorrelationTimeout = 10 * time.Second

func (h *Handler) correlateCVE(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQuerySecurityCVECorrelation,
		routeSecurityCVECorrelation,
		CapabilitySecurityCVECorrelation,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordCVECorrelationDuration(r.Context(), start, outcome)
		recordCVECorrelationError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	if querycontract.CapabilityUnsupported(h.profile(), CapabilitySecurityCVECorrelation) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w, r, http.StatusNotImplemented,
			"CVE correlation requires authoritative graph and supply-chain truth",
			querycontract.ErrorCodeUnsupportedCapability,
			CapabilitySecurityCVECorrelation,
			h.profile(),
			querycontract.RequiredProfile(CapabilitySecurityCVECorrelation),
		)
		return
	}

	cveID, err := normalizeAndValidateCVEID(r.PathValue("cve_id"))
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	span.SetAttributes(attribute.String("eshu.cve_id", cveID))

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordCVECorrelationDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := emptyCVECorrelationResponse(cveID, true)
		truth := querycontract.BuildTruthEnvelope(
			h.profile(),
			CapabilitySecurityCVECorrelation,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if h == nil || (h.Neo4j == nil && h.AdvisoryEvidence == nil && h.ImpactFindings == nil && h.SecurityAlerts == nil) {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "correlation backends are unavailable")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), cveCorrelationTimeout)
	defer cancel()

	resp, err := h.executeCVECorrelation(ctx, access, cveID)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, CapabilitySecurityCVECorrelation) {
			return
		}
		if errors.Is(err, impact.ErrFindingSupportsUnavailable) || errors.Is(err, advisory.ErrEvidenceSupportsUnavailable) {
			w.Header().Set("Retry-After", "30")
			querycontract.WriteContractError(
				w, r, http.StatusServiceUnavailable,
				"CVE correlation is unavailable: the supply-chain supports read model is not ready; retry after the supports backfill completes",
				querycontract.ErrorCodeBackendUnavailable,
				CapabilitySecurityCVECorrelation,
				h.profile(),
				querycontract.RequiredProfile(CapabilitySecurityCVECorrelation),
			)
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "CVE correlation query failed")
		return
	}

	truth := querycontract.BuildTruthEnvelope(
		h.profile(),
		CapabilitySecurityCVECorrelation,
		querycontract.TruthBasisAuthoritativeGraph,
		"correlated across advisory evidence, supply-chain impact findings, provider security alerts, OCI/SBOM records, and Neo4j CloudSecurityFinding / ToxicCombinationFinding nodes",
	)
	for _, b := range resp.MissingBridges {
		truth.Omissions = append(truth.Omissions, querycontract.TruthOmission{
			Section: b.Stage,
			Detail:  b.Code + ": " + b.Detail,
		})
	}

	recordCVECorrelationDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Int("eshu.code_repos_count", resp.Summary.CodeReposCount),
		attribute.Int("eshu.cloud_findings_count", resp.Summary.CloudFindingsCount),
		attribute.Bool("eshu.correlates_code_and_cloud", resp.Summary.CorrelatesCodeAndCloud),
	)
	if h.Logger != nil {
		h.Logger.DebugContext(r.Context(), "served CVE correlation",
			"cve_id", cveID,
			"code_repos", resp.Summary.CodeReposCount,
			"cloud_findings", resp.Summary.CloudFindingsCount,
			"toxic_hosts", resp.Summary.ToxicHostsCount,
			"scoped", access.Scoped(),
		)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func emptyCVECorrelationResponse(cveID string, scoped bool) CVECorrelationResponse {
	return CVECorrelationResponse{
		CVEID:          cveID,
		CodeImpact:     []CVECodeImpactItem{},
		SecurityAlerts: []CVESecurityAlertItem{},
		ContainersAndSBOMs: CVEContainersAndSBOMs{
			ContainerImages: []CVEContainerImageItem{},
			SBOMAttachments: []CVESBOMAttachmentItem{},
		},
		CloudRuntime:   []CloudSecurityFindingItem{},
		BlastRadius:    []CVEBlastRadiusHost{},
		MissingBridges: []MissingBridge{},
		Summary: CVECorrelationSummary{
			CloudAccounts: []string{},
		},
		Scoped: scoped,
	}
}

type cvePhase1Result struct {
	advisoryRows   []advisory.EvidenceRow
	impactRows     []impact.FindingRow
	alertRows      []supplychain.SecurityAlertReconciliationRow
	cloudFindings  []CloudSecurityFindingItem
	missingBridges []MissingBridge
}

func (h *Handler) executeCVECorrelation(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	cveID string,
) (CVECorrelationResponse, error) {
	resp := emptyCVECorrelationResponse(cveID, access.Scoped())
	p1, err := h.runCVECorrelationPhase1(ctx, access, cveID)
	if err != nil {
		return CVECorrelationResponse{}, err
	}
	resp.MissingBridges = append(resp.MissingBridges, p1.missingBridges...)
	resp.Vulnerability = buildVulnerabilitySummary(cveID, p1.advisoryRows)
	resp.CodeImpact = buildCodeImpactItems(p1.impactRows)
	resp.SecurityAlerts = buildSecurityAlertItems(p1.alertRows)
	resp.CloudRuntime = p1.cloudFindings

	nameRepoIDs, anchorRepoIDs, affectedCodeRepoIDs, codeDigests, cloudDigests, affectedResourceUIDs := collectPhase2Anchors(resp.CodeImpact, resp.SecurityAlerts, resp.CloudRuntime)
	if err := h.runCVECorrelationPhase2(ctx, access, &resp, nameRepoIDs, anchorRepoIDs, codeDigests, cloudDigests, affectedResourceUIDs); err != nil {
		return CVECorrelationResponse{}, err
	}

	resp.MissingBridges = finalizeMissingBridges(resp, affectedCodeRepoIDs, codeDigests, cloudDigests)
	resp.Summary = buildCVECorrelationSummary(resp)
	return resp, nil
}

func (h *Handler) runCVECorrelationPhase1(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	cveID string,
) (cvePhase1Result, error) {
	var (
		out      cvePhase1Result
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}
	addBridge := func(stage, code, detail string) {
		mu.Lock()
		out.missingBridges = append(out.missingBridges, MissingBridge{Stage: stage, Code: code, Detail: detail})
		mu.Unlock()
	}

	if h.AdvisoryEvidence != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows, err := h.AdvisoryEvidence.ListAdvisoryEvidence(ctx, advisory.EvidenceFilter{CVEID: cveID, Limit: 10})
			if err != nil {
				recordErr(err)
				return
			}
			mu.Lock()
			out.advisoryRows = rows
			mu.Unlock()
		}()
	} else {
		addBridge("advisory_evidence", "store_unavailable", "advisory evidence store is not configured")
	}

	if h.ImpactFindings != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			filter := impact.FindingFilter{CVEID: cveID, Limit: maxCorrelationCodeFindings}
			if access.Scoped() {
				filter.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
				filter.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
			}
			rows, err := h.ImpactFindings.ListSupplyChainImpactFindings(ctx, filter)
			if err != nil {
				recordErr(err)
				return
			}
			mu.Lock()
			out.impactRows = rows
			mu.Unlock()
		}()
	} else {
		addBridge("code_impact", "store_unavailable", "supply-chain impact findings store is not configured")
	}

	if h.SecurityAlerts != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			filter := supplychain.SecurityAlertReconciliationFilter{CVEID: cveID, Limit: maxCorrelationAlerts}
			if access.Scoped() {
				filter.AllowedSourceRepositoryIDs = access.RepositorySearchIDs()
			}
			rows, err := h.SecurityAlerts.ListSecurityAlertReconciliations(ctx, filter)
			if err != nil {
				recordErr(err)
				return
			}
			mu.Lock()
			out.alertRows = rows
			mu.Unlock()
		}()
	} else {
		addBridge("security_alerts", "store_unavailable", "security alert reconciliation store is not configured")
	}

	if h.Neo4j != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := h.fetchCVECorrelationCloudFindings(ctx, access, cveID)
			if err != nil {
				recordErr(err)
				return
			}
			mu.Lock()
			out.cloudFindings = items
			mu.Unlock()
		}()
	} else {
		addBridge("cloud_runtime", "store_unavailable", "graph backend is not configured")
	}

	wg.Wait()
	return out, firstErr
}

func (h *Handler) runCVECorrelationPhase2(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	resp *CVECorrelationResponse,
	nameRepoIDs, anchorRepoIDs, codeDigests, cloudDigests, affectedResourceUIDs []string,
) error {
	allDigests := mergeUniqueBounded(codeDigests, cloudDigests, maxCorrelationAnchorProbes)
	boundedRepos := mergeUniqueBounded(anchorRepoIDs, nil, maxCorrelationAnchorProbes)

	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		firstErr    error
		repoNameMap map[string]string
		images      []CVEContainerImageItem
		sboms       []CVESBOMAttachmentItem
		toxicHosts  []CVEBlastRadiusHost
		bridgeGaps  []MissingBridge
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	if h.Content != nil && len(nameRepoIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entries, err := h.Content.MatchRepositoriesByIDs(ctx, nameRepoIDs)
			if err != nil {
				recordErr(err)
				return
			}
			m := make(map[string]string, len(entries)*2)
			for _, e := range entries {
				name := strings.TrimSpace(e.RepoSlug)
				if name == "" {
					name = strings.TrimSpace(e.Name)
				}
				if name == "" {
					continue
				}
				if e.ID != "" {
					m[e.ID] = name
				}
				if e.ScopeID != "" {
					m[e.ScopeID] = name
				}
			}
			mu.Lock()
			repoNameMap = m
			mu.Unlock()
		}()
	}

	if len(allDigests) > 0 || len(boundedRepos) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Containers/SBOM leg failures degrade to missing bridges
			// inside fetchContainersAndSBOMs (#12439); they must not abort
			// the correlation the way cloud/toxic-host failures still do.
			imgs, atts, gaps := h.fetchContainersAndSBOMs(ctx, access, allDigests, boundedRepos)
			mu.Lock()
			images = imgs
			sboms = atts
			bridgeGaps = gaps
			mu.Unlock()
		}()
	}

	if h.Neo4j != nil && len(affectedResourceUIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hosts, err := h.fetchCVECorrelationToxicHosts(ctx, access, affectedResourceUIDs)
			if err != nil {
				recordErr(err)
				return
			}
			mu.Lock()
			toxicHosts = hosts
			mu.Unlock()
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}

	applyRepoNames(resp.CodeImpact, resp.SecurityAlerts, repoNameMap)
	if images != nil {
		resp.ContainersAndSBOMs.ContainerImages = images
	}
	if sboms != nil {
		resp.ContainersAndSBOMs.SBOMAttachments = sboms
	}
	if toxicHosts != nil {
		resp.BlastRadius = toxicHosts
	}
	resp.MissingBridges = append(resp.MissingBridges, bridgeGaps...)
	return nil
}
