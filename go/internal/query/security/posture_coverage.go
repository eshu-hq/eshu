// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
)

// Correlation coverage omission sections.
const (
	coverageSectionOCI        = "correlation_coverage.oci_labeled_pct"
	coverageSectionSBOM       = "correlation_coverage.sbom_coverage_pct"
	coverageSectionDependabot = "correlation_coverage.dependabot_matched_pct"
	coverageSectionK8s        = "correlation_coverage.k8s_workload_linked_pct"
	coverageSectionIaC        = "correlation_coverage.iac_owned_pct"
)

// sbomAttachedStatuses are the attachment_status values that count as an SBOM
// attached to its subject image.
var sbomAttachedStatuses = []string{"attached_verified", "attached_unverified", "attached_parse_only"}

func (h *Handler) launchPostureCoverageLegs(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *postureCollectorState,
	access querycontract.RepositoryAccessFilter,
	filters SecurityPostureFilters,
) {
	var grantIDs []string
	if access.Scoped() {
		grantIDs = access.WithCanonicalScopeRepositories().RepositorySearchIDs()
	}
	h.launchPostureContainerImageLeg(ctx, wg, state, grantIDs)
	h.launchPostureSBOMLeg(ctx, wg, state, grantIDs)
	h.launchPostureSecurityAlertLeg(ctx, wg, state, grantIDs)

	// k8s/iac coverage is global, so eligibility is checked first, as for
	// collector_readiness. A scoped or account/environment-filtered caller is
	// not eligible: NOT_OBSERVED omission and no outcome counter, with or
	// without a graph backend. An eligible caller without a graph backend
	// records not_configured, like cloud_findings and toxic_hosts.
	switch {
	case access.Scoped() || filters.AccountID != "" || filters.Environment != "":
		state.addOmission(coverageSectionK8s, "NOT_OBSERVED: global KubernetesWorkload coverage is omitted when scoped or account/environment filtered")
		state.addOmission(coverageSectionIaC, "NOT_OBSERVED: global CloudResource IaC ownership coverage is omitted when scoped or account/environment filtered")
	case h.Neo4j == nil:
		skipPostureLeg(ctx, state, postureLegK8sCoverage, coverageSectionK8s, "graph backend is not configured")
		skipPostureLeg(ctx, state, postureLegIaCCoverage, coverageSectionIaC, "graph backend is not configured")
	default:
		h.launchPostureGraphCoverageLegs(ctx, wg, state)
	}
}

func (h *Handler) launchPostureContainerImageLeg(ctx context.Context, wg *sync.WaitGroup, state *postureCollectorState, grantIDs []string) {
	if h.ContainerImageAggregates == nil {
		skipPostureLeg(ctx, state, postureLegContainerImages, coverageSectionOCI, "container image identity aggregate store is not configured")
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		cnt, err := h.ContainerImageAggregates.CountContainerImageIdentities(ctx, supplychain.ContainerImageIdentityAggregateFilter{
			AllowedSourceRepositoryIDs: grantIDs,
		})
		if err != nil {
			h.failPostureLeg(ctx, state, postureLegContainerImages, coverageSectionOCI, "container image identity aggregate", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegContainerImages, start, nil)
		state.mu.Lock()
		state.imgOK = true
		state.imgTotal = cnt.TotalIdentities
		state.imgExact = cnt.ByOutcome["exact_digest"]
		state.observed["container_images_total"] = state.imgTotal
		state.observed["container_images_exact_digest"] = state.imgExact
		state.mu.Unlock()
	}()
}

func (h *Handler) launchPostureSBOMLeg(ctx context.Context, wg *sync.WaitGroup, state *postureCollectorState, grantIDs []string) {
	if h.SBOMAttachmentAggregates == nil {
		skipPostureLeg(ctx, state, postureLegSBOMAttachments, coverageSectionSBOM, "SBOM attachment aggregate store is not configured")
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		cnt, err := h.SBOMAttachmentAggregates.CountSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentAggregateFilter{
			ArtifactKind:               "sbom",
			AllowedSourceRepositoryIDs: grantIDs,
		})
		if err != nil {
			h.failPostureLeg(ctx, state, postureLegSBOMAttachments, coverageSectionSBOM, "SBOM attachment aggregate", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegSBOMAttachments, start, nil)
		attached := 0
		for _, status := range sbomAttachedStatuses {
			attached += cnt.ByAttachmentStatus[status]
		}
		state.mu.Lock()
		state.sbomOK = true
		state.sbomDistinct = cnt.AttachedSBOMDistinctSubjectDigests
		state.observed["sbom_attached"] = attached
		state.observed["sbom_attached_distinct_digests"] = cnt.AttachedSBOMDistinctSubjectDigests
		state.mu.Unlock()
	}()
}

func (h *Handler) launchPostureSecurityAlertLeg(ctx context.Context, wg *sync.WaitGroup, state *postureCollectorState, grantIDs []string) {
	if h.SecurityAlertAggregates == nil {
		skipPostureLeg(ctx, state, postureLegSecurityAlerts, coverageSectionDependabot, "security alert reconciliation aggregate store is not configured")
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		cnt, err := h.SecurityAlertAggregates.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
			AllowedSourceRepositoryIDs: grantIDs,
		})
		if err != nil {
			h.failPostureLeg(ctx, state, postureLegSecurityAlerts, coverageSectionDependabot, "security alert reconciliation aggregate", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegSecurityAlerts, start, nil)
		state.mu.Lock()
		state.alertOK = true
		state.alertTot = cnt.TotalReconciliations
		state.alertMat = cnt.ByReconciliationStatus["matched"]
		state.observed["security_alerts_total"] = state.alertTot
		state.observed["security_alerts_matched"] = state.alertMat
		state.mu.Unlock()
	}()
}

func (h *Handler) launchPostureGraphCoverageLegs(ctx context.Context, wg *sync.WaitGroup, state *postureCollectorState) {
	wg.Add(2)
	go func() {
		defer wg.Done()
		start := time.Now()
		row, err := h.Neo4j.RunSingle(ctx, postureK8sCoverageCypher, nil)
		if err != nil {
			h.failPostureLeg(ctx, state, postureLegK8sCoverage, coverageSectionK8s, "kubernetes workload link coverage", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegK8sCoverage, start, nil)
		state.mu.Lock()
		state.k8sOK = true
		state.k8sTot = intValue(row["total_workloads"])
		state.k8sLinked = intValue(row["linked_workloads"])
		state.observed["k8s_workloads_total"] = state.k8sTot
		state.observed["k8s_workloads_linked"] = state.k8sLinked
		state.observed["k8s_workloads_live_bound"] = intValue(row["live_bound_workloads"])
		state.observed["k8s_workloads_gitops_synced"] = intValue(row["gitops_synced_workloads"])
		state.mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		start := time.Now()
		row, err := h.Neo4j.RunSingle(ctx, postureIaCCoverageCypher, nil)
		if err != nil {
			h.failPostureLeg(ctx, state, postureLegIaCCoverage, coverageSectionIaC, "cloud resource IaC ownership coverage", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegIaCCoverage, start, nil)
		state.mu.Lock()
		state.cloudOK = true
		state.cloudTot = intValue(row["total_cloud"])
		state.cloudOwn = intValue(row["owned_cloud"])
		state.observed["cloud_resources_total"] = state.cloudTot
		state.observed["cloud_resources_iac_owned"] = state.cloudOwn
		state.observed["cloud_resources_tag_correlated"] = intValue(row["tag_correlated_cloud"])
		state.observed["cloud_resources_derived_owned"] = intValue(row["derived_owned_cloud"])
		state.mu.Unlock()
	}()
}

// finalizePostureCoverage turns the collected counts into percentages. It runs
// after every leg goroutine has finished, so it reads state without the lock.
func (h *Handler) finalizePostureCoverage(state *postureCollectorState) {
	cov := PostureCorrelationCoverage{}
	if len(state.observed) > 0 {
		cov.ObservedCounts = state.observed
	}
	if state.imgOK {
		if state.imgTotal > 0 {
			cov.OCILabeledPct = pctPtr(state.imgExact, state.imgTotal)
		} else {
			state.addOmission(coverageSectionOCI, "NOT_OBSERVED: zero container image identities observed")
		}
	}
	cov.SBOMCoveragePct = finalizeSBOMCoverage(state)
	if state.k8sOK {
		if state.k8sTot > 0 {
			cov.K8sWorkloadLinkedPct = pctPtr(state.k8sLinked, state.k8sTot)
		} else {
			state.addOmission(coverageSectionK8s, "NOT_OBSERVED: zero KubernetesWorkload nodes observed")
		}
	}
	if state.cloudOK {
		if state.cloudTot > 0 {
			cov.IaCOwnedPct = pctPtr(state.cloudOwn, state.cloudTot)
		} else {
			state.addOmission(coverageSectionIaC, "NOT_OBSERVED: zero CloudResource nodes observed")
		}
	}
	if state.alertOK {
		if state.alertTot > 0 {
			cov.DependabotMatchedPct = pctPtr(state.alertMat, state.alertTot)
		} else {
			state.addOmission(coverageSectionDependabot, "NOT_OBSERVED: zero security alert reconciliations observed")
		}
	}
	state.resp.CorrelationCoverage = cov
}

// finalizeSBOMCoverage divides distinct attached SBOM subject digests by
// exact-digest container image identities, so both sides count digests. A
// numerator above the denominator means attached digests fall outside the
// exact-digest image set; the ratio is then withheld with an omission instead
// of being clamped to 100%.
func finalizeSBOMCoverage(state *postureCollectorState) *float64 {
	switch {
	case state.sbomOK && !state.imgOK:
		state.addOmission(coverageSectionSBOM, "SBOM coverage denominator unavailable because container image identity aggregates were not read")
		return nil
	case !state.sbomOK || !state.imgOK:
		return nil
	case state.imgExact <= 0:
		state.addOmission(coverageSectionSBOM, "NOT_OBSERVED: zero exact-digest container images available for SBOM coverage denominator")
		return nil
	case state.sbomDistinct > state.imgExact:
		state.addOmission(coverageSectionSBOM, fmt.Sprintf(
			"sbom_attached_distinct_digests (%d) exceeds container_images_exact_digest (%d); attached SBOM digests outside the exact-digest image set make the ratio undefined",
			state.sbomDistinct, state.imgExact,
		))
		return nil
	default:
		return pctPtr(state.sbomDistinct, state.imgExact)
	}
}

func pctPtr(num, den int) *float64 {
	if den <= 0 {
		return nil
	}
	v := math.Round((float64(num)/float64(den))*1000.0) / 10.0
	if v > 100.0 {
		v = 100.0
	}
	if v < 0.0 {
		v = 0.0
	}
	return &v
}
