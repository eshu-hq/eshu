// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type postureCollectorState struct {
	mu        sync.Mutex
	resp      SecurityPostureResponse
	observed  map[string]int
	omissions []querycontract.TruthOmission
	fatalErr  error
	imgOK     bool
	sbomOK    bool
	alertOK   bool
	k8sOK     bool
	cloudOK   bool
	imgTotal  int
	imgExact  int
	sbomAtt   int
	alertTot  int
	alertMat  int
	k8sTot    int
	k8sLinked int
	cloudTot  int
	cloudOwn  int
}

func sortTruthOmissions(omissions []querycontract.TruthOmission) {
	sort.Slice(omissions, func(i, j int) bool {
		if omissions[i].Section != omissions[j].Section {
			return omissions[i].Section < omissions[j].Section
		}
		return omissions[i].Detail < omissions[j].Detail
	})
}

func hardcodedSecretGrantScope(access querycontract.RepositoryAccessFilter) (allowedRepoIDs []string, blocked bool) {
	if !access.Scoped() {
		return nil, false
	}
	allowedRepoIDs = access.WithCanonicalScopeRepositories().RepositorySearchIDs()
	if len(allowedRepoIDs) == 0 {
		return nil, true
	}
	return allowedRepoIDs, false
}

func (s *postureCollectorState) recordFatal(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.fatalErr == nil {
		s.fatalErr = err
	}
	s.mu.Unlock()
}

func (s *postureCollectorState) addOmission(section, detail string) {
	s.mu.Lock()
	s.omissions = append(s.omissions, querycontract.TruthOmission{Section: section, Detail: detail})
	s.mu.Unlock()
}

func (h *Handler) executeSecurityPosture(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	filters SecurityPostureFilters,
) (SecurityPostureResponse, []querycontract.TruthOmission, error) {
	state := &postureCollectorState{
		resp:     emptyPostureResponse(filters, access.Scoped()),
		observed: map[string]int{},
	}
	if filters.AccountID != "" {
		state.addOmission("account_id_scope", "account_id filters cloud_findings and toxic_hosts; repository-level supply-chain and secret counts reflect caller repository scope")
	}

	var wg sync.WaitGroup
	h.launchPostureCodeLeg(ctx, &wg, state, access, filters)
	h.launchPostureGraphLegs(ctx, &wg, state, access, filters)
	h.launchPostureSecretsAndReadinessLegs(ctx, &wg, state, access, filters)
	h.launchPostureCoverageLegs(ctx, &wg, state, access, filters)

	wg.Wait()
	if state.fatalErr != nil {
		return SecurityPostureResponse{}, nil, state.fatalErr
	}

	h.finalizePostureCoverage(state)
	sortTruthOmissions(state.omissions)
	return state.resp, state.omissions, nil
}

func (h *Handler) launchPostureCodeLeg(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *postureCollectorState,
	access querycontract.RepositoryAccessFilter,
	filters SecurityPostureFilters,
) {
	if h.ImpactAggregates == nil {
		state.addOmission("code_supply_chain", "supply-chain impact aggregate store is not configured")
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		f := impact.AggregateFilter{Environment: filters.Environment}
		if access.Scoped() {
			f.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
			f.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
		}
		cnt, err := h.ImpactAggregates.CountSupplyChainImpactFindings(ctx, f)
		if err != nil {
			if isSupportsUnavailableError(err) {
				state.recordFatal(err)
				return
			}
			state.addOmission("code_supply_chain", "supply-chain impact aggregate read failed")
			return
		}
		reposPage, rErr := h.ImpactAggregates.SupplyChainImpactInventory(ctx, f, impact.InventoryByRepository, postureMaxInventoryRepos+1, 0)
		pkgsPage, pErr := h.ImpactAggregates.SupplyChainImpactInventory(ctx, f, impact.InventoryByPackage, postureMaxInventoryPackages+1, 0)
		if isSupportsUnavailableError(rErr) {
			state.recordFatal(rErr)
			return
		}
		if isSupportsUnavailableError(pErr) {
			state.recordFatal(pErr)
			return
		}
		affectedRepos := 0
		if rErr != nil {
			state.addOmission("code_supply_chain.affected_repos", "supply-chain affected repository inventory read failed")
		} else {
			affectedRepos = len(reposPage.Rows)
			if affectedRepos > postureMaxInventoryRepos {
				affectedRepos = postureMaxInventoryRepos
				state.addOmission("code_supply_chain.affected_repos", fmt.Sprintf("affected_repos count capped at %d", postureMaxInventoryRepos))
			}
		}
		affectedPackages := 0
		if pErr != nil {
			state.addOmission("code_supply_chain.affected_packages", "supply-chain affected package inventory read failed")
		} else {
			affectedPackages = len(pkgsPage.Rows)
			if affectedPackages > postureMaxInventoryPackages {
				affectedPackages = postureMaxInventoryPackages
				state.addOmission("code_supply_chain.affected_packages", fmt.Sprintf("affected_packages count capped at %d", postureMaxInventoryPackages))
			}
		}
		bySev := cnt.BySeverity
		if bySev == nil {
			bySev = map[string]int{}
		}
		state.mu.Lock()
		state.resp.CodeSupplyChain = PostureCodeSupplyChain{
			TotalFindings:    cnt.TotalFindings,
			AffectedFindings: cnt.AffectedFindings,
			AffectedRepos:    affectedRepos,
			AffectedPackages: affectedPackages,
			BySeverity:       bySev,
			ByPriorityBucket: cnt.ByPriorityBucket,
			Available:        true,
		}
		state.mu.Unlock()
	}()
}

func (h *Handler) launchPostureGraphLegs(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *postureCollectorState,
	access querycontract.RepositoryAccessFilter,
	filters SecurityPostureFilters,
) {
	if h.Neo4j == nil {
		state.addOmission("cloud_findings", "graph backend is not configured")
		state.addOmission("toxic_hosts", "graph backend is not configured")
		return
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		cypher, params := buildPostureCloudFindingsQuery(access, filters.AccountID)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		if err != nil {
			state.recordFatal(err)
			return
		}
		decoded := decodePostureCloudFindings(rows)
		state.mu.Lock()
		state.resp.CloudFindings = decoded
		state.mu.Unlock()
	}()
	go func() {
		defer wg.Done()
		cypher, params := buildPostureToxicHostsQuery(access, filters.AccountID, filters.Environment)
		row, err := h.Neo4j.RunSingle(ctx, cypher, params)
		if err != nil {
			state.recordFatal(err)
			return
		}
		decoded := decodePostureToxicHosts(row)
		state.mu.Lock()
		state.resp.ToxicHosts = decoded
		state.mu.Unlock()
	}()
}

func (h *Handler) launchPostureSecretsAndReadinessLegs(
	ctx context.Context,
	wg *sync.WaitGroup,
	state *postureCollectorState,
	access querycontract.RepositoryAccessFilter,
	filters SecurityPostureFilters,
) {
	if inv, ok := h.Content.(codequery.HardcodedSecretInvestigator); ok && h.Content != nil {
		allowedRepoIDs, blocked := hardcodedSecretGrantScope(access)
		if blocked {
			state.mu.Lock()
			state.resp.HardcodedSecrets = PostureHardcodedSecrets{
				ByKind:     map[string]int{},
				BySeverity: map[string]int{},
				Available:  true,
			}
			state.mu.Unlock()
		} else {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := codequery.HardcodedSecretInvestigationRequest{
					Limit:                postureMaxHardcodedSecretSample + 1,
					AllowedRepositoryIDs: allowedRepoIDs,
				}
				rows, err := inv.InvestigateHardcodedSecrets(ctx, req)
				if err != nil {
					state.addOmission("hardcoded_secrets", "hardcoded secret candidate read failed")
					return
				}
				truncated := len(rows) > postureMaxHardcodedSecretSample
				if truncated {
					rows = rows[:postureMaxHardcodedSecretSample]
				}
				byKind := map[string]int{}
				bySev := map[string]int{}
				for _, row := range rows {
					if row.FindingKind != "" {
						byKind[row.FindingKind]++
					}
					if row.Severity != "" {
						bySev[row.Severity]++
					}
				}
				state.mu.Lock()
				state.resp.HardcodedSecrets = PostureHardcodedSecrets{
					CandidateCount: len(rows),
					Truncated:      truncated,
					ByKind:         byKind,
					BySeverity:     bySev,
					Available:      true,
				}
				state.mu.Unlock()
			}()
		}
	} else {
		state.addOmission("hardcoded_secrets", "hardcoded secret investigator store is not configured")
	}

	switch {
	case access.Scoped():
		state.addOmission("collector_readiness", "NOT_OBSERVED: global collector fleet readiness is omitted for scoped callers")
	case h.CollectorReadiness == nil:
		state.addOmission("collector_readiness", "collector readiness summary store is not configured")
	default:
		if filters.AccountID != "" || filters.Environment != "" {
			state.addOmission("collector_readiness", "collector_readiness counts are deployment-wide and not filtered by account_id or environment")
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			summary, err := h.CollectorReadiness.SummarizeCollectorReadiness(ctx)
			if err != nil {
				state.addOmission("collector_readiness", "collector readiness summary read failed")
				return
			}
			state.mu.Lock()
			state.resp.CollectorReadiness = summary
			state.mu.Unlock()
		}()
	}
}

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
	if h.ContainerImageAggregates != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cnt, err := h.ContainerImageAggregates.CountContainerImageIdentities(ctx, supplychain.ContainerImageIdentityAggregateFilter{
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				state.addOmission("correlation_coverage.oci_labeled_pct", "container image identity aggregate read failed")
				return
			}
			state.mu.Lock()
			state.imgOK = true
			state.imgTotal = cnt.TotalIdentities
			state.imgExact = cnt.ByOutcome["exact_digest"]
			state.observed["container_images_total"] = state.imgTotal
			state.observed["container_images_exact_digest"] = state.imgExact
			state.mu.Unlock()
		}()
	} else {
		state.addOmission("correlation_coverage.oci_labeled_pct", "container image identity aggregate store is not configured")
	}

	if h.SBOMAttachmentAggregates != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cnt, err := h.SBOMAttachmentAggregates.CountSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentAggregateFilter{
				ArtifactKind:               "sbom",
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				state.addOmission("correlation_coverage.sbom_coverage_pct", "SBOM attachment aggregate read failed")
				return
			}
			attached := cnt.ByAttachmentStatus["attached_verified"] +
				cnt.ByAttachmentStatus["attached_unverified"] +
				cnt.ByAttachmentStatus["attached_parse_only"]
			state.mu.Lock()
			state.sbomOK = true
			state.sbomAtt = attached
			state.observed["sbom_attached"] = attached
			state.mu.Unlock()
		}()
	} else {
		state.addOmission("correlation_coverage.sbom_coverage_pct", "SBOM attachment aggregate store is not configured")
	}

	if h.SecurityAlertAggregates != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cnt, err := h.SecurityAlertAggregates.CountSecurityAlertReconciliations(ctx, supplychain.SecurityAlertReconciliationAggregateFilter{
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				state.addOmission("correlation_coverage.dependabot_matched_pct", "security alert reconciliation aggregate read failed")
				return
			}
			state.mu.Lock()
			state.alertOK = true
			state.alertTot = cnt.TotalReconciliations
			state.alertMat = cnt.ByReconciliationStatus["matched"]
			state.observed["security_alerts_total"] = state.alertTot
			state.observed["security_alerts_matched"] = state.alertMat
			state.mu.Unlock()
		}()
	} else {
		state.addOmission("correlation_coverage.dependabot_matched_pct", "security alert reconciliation aggregate store is not configured")
	}

	globalGraphCoverage := h.Neo4j != nil && !access.Scoped() && filters.AccountID == "" && filters.Environment == ""
	if globalGraphCoverage {
		wg.Add(2)
		go func() {
			defer wg.Done()
			row, err := h.Neo4j.RunSingle(ctx, postureK8sCoverageCypher, nil)
			if err != nil {
				state.addOmission("correlation_coverage.k8s_workload_linked_pct", "kubernetes workload link coverage read failed")
				return
			}
			state.mu.Lock()
			state.k8sOK = true
			state.k8sTot = intValue(row["total_workloads"])
			state.k8sLinked = intValue(row["linked_workloads"])
			state.observed["k8s_workloads_total"] = state.k8sTot
			state.observed["k8s_workloads_linked"] = state.k8sLinked
			state.mu.Unlock()
		}()
		go func() {
			defer wg.Done()
			row, err := h.Neo4j.RunSingle(ctx, postureIaCCoverageCypher, nil)
			if err != nil {
				state.addOmission("correlation_coverage.iac_owned_pct", "cloud resource IaC ownership coverage read failed")
				return
			}
			state.mu.Lock()
			state.cloudOK = true
			state.cloudTot = intValue(row["total_cloud"])
			state.cloudOwn = intValue(row["owned_cloud"])
			state.observed["cloud_resources_total"] = state.cloudTot
			state.observed["cloud_resources_iac_owned"] = state.cloudOwn
			state.mu.Unlock()
		}()
	} else if h.Neo4j != nil {
		state.addOmission("correlation_coverage.k8s_workload_linked_pct", "NOT_OBSERVED: global KubernetesWorkload coverage is omitted when scoped or account/environment filtered")
		state.addOmission("correlation_coverage.iac_owned_pct", "NOT_OBSERVED: global CloudResource IaC ownership coverage is omitted when scoped or account/environment filtered")
	}
}

func (h *Handler) finalizePostureCoverage(state *postureCollectorState) {
	cov := PostureCorrelationCoverage{}
	if len(state.observed) > 0 {
		cov.ObservedCounts = state.observed
	}
	if state.imgOK {
		if state.imgTotal > 0 {
			cov.OCILabeledPct = pctPtr(state.imgExact, state.imgTotal)
		} else {
			state.addOmission("correlation_coverage.oci_labeled_pct", "NOT_OBSERVED: zero container image identities observed")
		}
	}
	if state.imgOK && state.sbomOK {
		if state.imgTotal > 0 {
			cov.SBOMCoveragePct = pctPtr(min(state.sbomAtt, state.imgTotal), state.imgTotal)
		} else {
			state.addOmission("correlation_coverage.sbom_coverage_pct", "NOT_OBSERVED: zero container image identities available for SBOM coverage denominator")
		}
	} else if state.sbomOK {
		state.addOmission("correlation_coverage.sbom_coverage_pct", "SBOM coverage denominator unavailable because container image identity aggregates were not read")
	}
	if state.k8sOK {
		if state.k8sTot > 0 {
			cov.K8sWorkloadLinkedPct = pctPtr(state.k8sLinked, state.k8sTot)
		} else {
			state.addOmission("correlation_coverage.k8s_workload_linked_pct", "NOT_OBSERVED: zero KubernetesWorkload nodes observed")
		}
	}
	if state.cloudOK {
		if state.cloudTot > 0 {
			cov.IaCOwnedPct = pctPtr(state.cloudOwn, state.cloudTot)
		} else {
			state.addOmission("correlation_coverage.iac_owned_pct", "NOT_OBSERVED: zero CloudResource nodes observed")
		}
	}
	if state.alertOK {
		if state.alertTot > 0 {
			cov.DependabotMatchedPct = pctPtr(state.alertMat, state.alertTot)
		} else {
			state.addOmission("correlation_coverage.dependabot_matched_pct", "NOT_OBSERVED: zero security alert reconciliations observed")
		}
	}
	state.resp.CorrelationCoverage = cov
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
