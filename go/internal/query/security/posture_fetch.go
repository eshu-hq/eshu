// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/codequery"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

type postureCollectorState struct {
	mu        sync.Mutex
	resp      SecurityPostureResponse
	observed  map[string]int
	omissions []querycontract.TruthOmission
	fatalErr  error
	// budget is the effective read budget, named in timed-out leg omissions.
	budget       time.Duration
	imgOK        bool
	sbomOK       bool
	alertOK      bool
	k8sOK        bool
	cloudOK      bool
	imgTotal     int
	imgExact     int
	sbomDistinct int
	alertTot     int
	alertMat     int
	k8sTot       int
	k8sLinked    int
	cloudTot     int
	cloudOwn     int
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
	budget time.Duration,
) (SecurityPostureResponse, []querycontract.TruthOmission, error) {
	state := &postureCollectorState{
		resp:     emptyPostureResponse(filters, access.Scoped()),
		observed: map[string]int{},
		budget:   budget,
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
		skipPostureLeg(ctx, state, postureLegCodeSupplyChain, "code_supply_chain", "supply-chain impact aggregate store is not configured")
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		f := impact.AggregateFilter{Environment: filters.Environment}
		if access.Scoped() {
			f.AllowedRepositoryIDs = append([]string(nil), access.AllowedRepositoryIDs...)
			f.AllowedScopeIDs = append([]string(nil), access.AllowedScopeIDs...)
		}
		cnt, err := h.ImpactAggregates.CountSupplyChainImpactFindings(ctx, f)
		if err != nil {
			if isSupportsUnavailableError(err) {
				h.finishPostureLeg(ctx, postureLegCodeSupplyChain, start, err)
				state.recordFatal(err)
				return
			}
			h.failPostureLeg(ctx, state, postureLegCodeSupplyChain, "code_supply_chain", "supply-chain impact aggregate", start, err)
			return
		}
		h.finishPostureLeg(ctx, postureLegCodeSupplyChain, start, nil)
		bySev := cnt.BySeverity
		if bySev == nil {
			bySev = map[string]int{}
		}
		state.mu.Lock()
		state.resp.CodeSupplyChain = PostureCodeSupplyChain{
			TotalFindings:    cnt.TotalFindings,
			AffectedFindings: cnt.AffectedFindings,
			AffectedRepos:    cnt.AffectedRepositories,
			AffectedPackages: cnt.AffectedPackages,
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
		skipPostureLeg(ctx, state, postureLegCloudFindings, "cloud_findings", "graph backend is not configured")
		skipPostureLeg(ctx, state, postureLegToxicHosts, "toxic_hosts", "graph backend is not configured")
		return
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		start := time.Now()
		cypher, params := buildPostureCloudFindingsQuery(access, filters.AccountID)
		rows, err := h.Neo4j.Run(ctx, cypher, params)
		h.finishPostureLeg(ctx, postureLegCloudFindings, start, err)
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
		start := time.Now()
		cypher, params := buildPostureToxicHostsQuery(access, filters.AccountID, filters.Environment)
		row, err := h.Neo4j.RunSingle(ctx, cypher, params)
		h.finishPostureLeg(ctx, postureLegToxicHosts, start, err)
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
				start := time.Now()
				req := codequery.HardcodedSecretInvestigationRequest{
					Limit:                postureMaxHardcodedSecretSample + 1,
					AllowedRepositoryIDs: allowedRepoIDs,
				}
				rows, err := inv.InvestigateHardcodedSecrets(ctx, req)
				if err != nil {
					h.failPostureLeg(ctx, state, postureLegHardcodedSecrets, "hardcoded_secrets", "hardcoded secret candidate", start, err)
					return
				}
				h.finishPostureLeg(ctx, postureLegHardcodedSecrets, start, nil)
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
		skipPostureLeg(ctx, state, postureLegHardcodedSecrets, "hardcoded_secrets", "hardcoded secret investigator store is not configured")
	}

	switch {
	case access.Scoped():
		state.addOmission("collector_readiness", "NOT_OBSERVED: global collector fleet readiness is omitted for scoped callers")
	case h.CollectorReadiness == nil:
		skipPostureLeg(ctx, state, postureLegCollectorReadiness, "collector_readiness", "collector readiness summary store is not configured")
	default:
		if filters.AccountID != "" || filters.Environment != "" {
			state.addOmission("collector_readiness", "collector_readiness counts are deployment-wide and not filtered by account_id or environment")
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			summary, err := h.CollectorReadiness.SummarizeCollectorReadiness(ctx)
			if err != nil {
				h.failPostureLeg(ctx, state, postureLegCollectorReadiness, "collector_readiness", "collector readiness summary", start, err)
				return
			}
			h.finishPostureLeg(ctx, postureLegCollectorReadiness, start, nil)
			state.mu.Lock()
			state.resp.CollectorReadiness = summary
			state.mu.Unlock()
		}()
	}
}
