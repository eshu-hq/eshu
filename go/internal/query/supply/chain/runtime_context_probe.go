// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// Runtime-evidence read-model types live in
// internal/query/supply/chain/impact (#6060 lane A); the aliases in
// compat_supply_chain.go keep this probe compiling unchanged until
// the hub PR3 moves the probes.

const supplyChainRuntimeContextTruthBasis = "read_time_resolved"

// supplyChainImpactRuntimeContextReader is the optional store capability the
// findings handler type-asserts on its ImpactFindings store to resolve
// per-repository runtime context at read time. A store that does not
// implement it (legacy, test double) leaves rows untouched — the response
// degrades to the pre-#5746 shape rather than erroring. The final two slices
// carry scoped-token repository and ingestion-scope grants; both empty means
// unrestricted, matching the runtime-filter SQL contract.
type supplyChainImpactRuntimeContextReader interface {
	ListSupplyChainImpactRuntimeContext(
		context.Context,
		[]string,
		[]string,
		[]string,
	) (map[string]impact.RuntimeContext, error)
}

// impact.RuntimeEnvironmentCandidate moved to
// internal/query/supply/chain/impact with the other runtime-evidence
// read-model types (#6060 lane A); see compat_supply_chain.go.

// packet.RuntimeEnvironmentEvidenceProbe moved to
// internal/query/supply/chain/impact with the other runtime-evidence
// read-model types (#6060 lane A); see compat_supply_chain.go.

type supplyChainImpactRuntimeEnvironmentReader interface {
	ListSupplyChainImpactRuntimeEnvironmentEvidence(
		context.Context,
		[]impact.RuntimeEnvironmentCandidate,
		[]string,
		[]string,
	) (map[string]map[string]string, error)
}

type supplyChainImpactKubernetesNamespaceEnvironmentReader interface {
	ListSupplyChainImpactKubernetesNamespaceEnvironments(
		context.Context,
		[]string,
		[]string,
		[]string,
	) (map[string][]string, error)
}

// MaxRuntimeEnvironmentCandidates bounds the total number of runtime
// environment candidates PlanRuntimeEnvironmentCandidates plans for evidence
// lookup across all rows in one call, sharing the findings page-size limit so
// the bound stays inside the same proven join shape.
const MaxRuntimeEnvironmentCandidates = ImpactFindingMaxLimit

// RuntimeEnvironmentPlan pairs one finding's runtime-environment candidates
// with the probe metadata describing the bounded confirmation work still
// needed for them.
type RuntimeEnvironmentPlan struct {
	candidates []impact.RuntimeEnvironmentCandidate
	metadata   *packet.RuntimeEnvironmentEvidenceProbe
}

// applySupplyChainRuntimeContext resolves each finding row's runtime context
// (workloads, services, deployments, environments, catalog refs) from its
// repository_id at QUERY time and attaches it to the row as
// RuntimeContext — read-time resolution instead of reduce-time baking
// (issue #5746; reduce-time baking was disproven because the workload facts
// commit seconds after the finding and nothing re-triggers it).
//
// Rows with no repository anchor are skipped untouched. Rows whose repository
// has no runtime facts yet (fresh ingest) get an honest empty, labeled
// context — absence is "current state of knowledge", not an error, and it
// self-heals on the next read. The probe NEVER writes the resolved IDs into
// the baked WorkloadIDs/ServiceIDs/Environments fields; #5747 makes filters
// consult current active runtime facts directly instead.
//
// A reader error is propagated (the caller maps graph sentinels to the
// bounded retryable envelope and everything else to a plain 500) rather than
// serving an empty context that could be misread as "nothing runs this",
// matching the cloud-runtime probe's fail-loud contract. Scoped access is
// forwarded to the reader so response hydration and runtime filters cannot
// disagree about which current facts the caller may observe.
func (h *Handler) applySupplyChainRuntimeContext(
	ctx context.Context,
	rows []impact.FindingRow,
	access querycontract.RepositoryAccessFilter,
) error {
	if h == nil || len(rows) == 0 {
		return nil
	}
	reader, _ := h.ImpactFindings.(supplyChainImpactRuntimeContextReader)
	k8sEnvReader, _ := h.ImpactFindings.(supplyChainImpactKubernetesNamespaceEnvironmentReader)
	if reader == nil && k8sEnvReader == nil {
		return nil
	}
	seenRepos := make(map[string]struct{}, len(rows))
	repositoryIDs := make([]string, 0, len(rows))
	seenDigests := make(map[string]struct{}, len(rows))
	subjectDigests := make([]string, 0, len(rows))
	for _, row := range rows {
		if repositoryID := strings.TrimSpace(row.RepositoryID); repositoryID != "" {
			if _, dup := seenRepos[repositoryID]; !dup {
				seenRepos[repositoryID] = struct{}{}
				repositoryIDs = append(repositoryIDs, repositoryID)
			}
		}
		if digest := strings.TrimSpace(row.SubjectDigest); digest != "" {
			if _, dup := seenDigests[digest]; !dup {
				seenDigests[digest] = struct{}{}
				subjectDigests = append(subjectDigests, digest)
			}
		}
	}
	if len(repositoryIDs) == 0 && len(subjectDigests) == 0 {
		return nil
	}
	var allowedRepositoryIDs, allowedScopeIDs []string
	if access.Scoped() {
		allowedRepositoryIDs = access.AllowedRepositoryIDs
		allowedScopeIDs = access.AllowedScopeIDs
	}
	byRepo := map[string]impact.RuntimeContext{}
	byDigest := map[string]map[string]string{}
	environmentPlans := make([]RuntimeEnvironmentPlan, len(rows))
	if reader != nil && len(repositoryIDs) > 0 {
		var err error
		byRepo, err = reader.ListSupplyChainImpactRuntimeContext(
			ctx,
			repositoryIDs,
			allowedRepositoryIDs,
			allowedScopeIDs,
		)
		if err != nil {
			return err
		}
		if environmentReader, ok := h.ImpactFindings.(supplyChainImpactRuntimeEnvironmentReader); ok && environmentReader != nil {
			candidates, plans := PlanRuntimeEnvironmentCandidates(rows, byRepo)
			environmentPlans = plans
			if len(candidates) > 0 {
				byDigest, err = environmentReader.ListSupplyChainImpactRuntimeEnvironmentEvidence(
					ctx,
					candidates,
					allowedRepositoryIDs,
					allowedScopeIDs,
				)
				if err != nil {
					return err
				}
			}
		}
	}
	// Resolve digest-keyed live KubernetesNamespace (#5434/#12160) environments
	// separately AFTER PlanRuntimeEnvironmentCandidates so they never fold into
	// byRepo, never consume CI/CD probe budget, and never fabricate #5426
	// EnvironmentEvidence.
	var byDigestK8sEnvs map[string][]string
	if k8sEnvReader != nil && len(subjectDigests) > 0 {
		var err error
		byDigestK8sEnvs, err = k8sEnvReader.ListSupplyChainImpactKubernetesNamespaceEnvironments(
			ctx,
			subjectDigests,
			allowedRepositoryIDs,
			allowedScopeIDs,
		)
		if err != nil {
			return err
		}
	}
	for i := range rows {
		repositoryID := strings.TrimSpace(rows[i].RepositoryID)
		subjectDigest := strings.TrimSpace(rows[i].SubjectDigest)
		k8sEnvs := byDigestK8sEnvs[subjectDigest]
		if repositoryID == "" {
			if len(k8sEnvs) == 0 {
				continue
			}
			rows[i].RuntimeContext = &packet.RuntimeContextResult{
				TruthBasis:   supplyChainRuntimeContextTruthBasis,
				Environments: UniqueSortedNonEmpty(k8sEnvs),
			}
			continue
		}
		if reader == nil {
			if len(k8sEnvs) == 0 {
				continue
			}
			rows[i].RuntimeContext = &packet.RuntimeContextResult{
				TruthBasis:   supplyChainRuntimeContextTruthBasis,
				Environments: UniqueSortedNonEmpty(k8sEnvs),
			}
			continue
		}
		resolved := byRepo[repositoryID]
		digestEvidence := supplyChainRuntimeEnvironmentEvidenceForPlan(
			environmentPlans[i],
			byDigest,
		)
		mergedEnvs := make([]string, 0, len(resolved.Environments)+len(digestEvidence)+len(k8sEnvs))
		mergedEnvs = append(mergedEnvs, resolved.Environments...)
		mergedEnvs = append(mergedEnvs, mapStringKeys(digestEvidence)...)
		mergedEnvs = append(mergedEnvs, k8sEnvs...)
		rows[i].RuntimeContext = &packet.RuntimeContextResult{
			TruthBasis:               supplyChainRuntimeContextTruthBasis,
			WorkloadIDs:              UniqueSortedNonEmpty(resolved.WorkloadIDs),
			ServiceIDs:               UniqueSortedNonEmpty(resolved.ServiceIDs),
			DeploymentIDs:            UniqueSortedNonEmpty(resolved.DeploymentIDs),
			Environments:             UniqueSortedNonEmpty(mergedEnvs),
			EnvironmentEvidence:      digestEvidence,
			EnvironmentEvidenceProbe: environmentPlans[i].metadata,
			CatalogEntityRefs:        UniqueSortedNonEmpty(resolved.CatalogEntityRefs),
			CatalogOwnerRefs:         UniqueSortedNonEmpty(resolved.CatalogOwnerRefs),
		}
	}
	return nil
}

func supplyChainRuntimeEnvironmentEvidenceForPlan(
	plan RuntimeEnvironmentPlan,
	byDigest map[string]map[string]string,
) map[string]string {
	var out map[string]string
	for _, candidate := range plan.candidates {
		digest := strings.TrimSpace(candidate.SubjectDigest)
		environment := strings.TrimSpace(candidate.Environment)
		evidence, ok := byDigest[digest][environment]
		if !ok {
			continue
		}
		out = impact.RecordRuntimeEnvironmentEvidence(out, environment, evidence)
	}
	return out
}

// PlanRuntimeEnvironmentCandidates builds, for each row, the set of
// subject-digest/environment candidates worth probing for runtime evidence
// (row-declared environments plus its repository's resolved runtime
// environments), round-robins the shared MaxRuntimeEnvironmentCandidates
// budget across rows so no single row starves the rest, and returns both the
// deduplicated, sorted candidate list to look up and the per-row plans
// (including truncation metadata) that pair back to it.
func PlanRuntimeEnvironmentCandidates(
	rows []impact.FindingRow,
	byRepo map[string]impact.RuntimeContext,
) ([]impact.RuntimeEnvironmentCandidate, []RuntimeEnvironmentPlan) {
	plans := make([]RuntimeEnvironmentPlan, len(rows))
	available := make([][]impact.RuntimeEnvironmentCandidate, len(rows))
	for rowIndex, row := range rows {
		digest := strings.TrimSpace(row.SubjectDigest)
		if digest == "" {
			continue
		}
		repositoryContext := byRepo[strings.TrimSpace(row.RepositoryID)]
		environments := UniqueSortedNonEmpty(append(
			append([]string(nil), row.Environments...),
			repositoryContext.Environments...,
		))
		for _, environment := range environments {
			available[rowIndex] = append(available[rowIndex], impact.RuntimeEnvironmentCandidate{
				SubjectDigest: digest,
				Environment:   environment,
			})
		}
	}
	remaining := MaxRuntimeEnvironmentCandidates
	for round := 0; remaining > 0; round++ {
		progress := false
		for rowIndex := range available {
			if round >= len(available[rowIndex]) || remaining == 0 {
				continue
			}
			plans[rowIndex].candidates = append(plans[rowIndex].candidates, available[rowIndex][round])
			remaining--
			progress = true
		}
		if !progress {
			break
		}
	}
	unique := make(map[string]impact.RuntimeEnvironmentCandidate)
	for rowIndex := range plans {
		if len(available[rowIndex]) == 0 {
			continue
		}
		plans[rowIndex].metadata = &packet.RuntimeEnvironmentEvidenceProbe{
			CandidateLimit:      len(plans[rowIndex].candidates),
			CandidatesTruncated: len(plans[rowIndex].candidates) < len(available[rowIndex]),
		}
		for _, candidate := range plans[rowIndex].candidates {
			unique[candidate.SubjectDigest+"\x00"+candidate.Environment] = candidate
		}
	}
	keys := make([]string, 0, len(unique))
	for key := range unique {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]impact.RuntimeEnvironmentCandidate, 0, len(keys))
	for _, key := range keys {
		out = append(out, unique[key])
	}
	return out, plans
}

func mapStringKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}
