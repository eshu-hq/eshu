// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"

	environment "github.com/eshu-hq/eshu/go/internal/env/model"

	workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"
)

// EvidenceSourceWorkloads identifies workload finalization evidence emitted by
// reducer-owned projection.
const EvidenceSourceWorkloads = "finalization/workloads"

var environmentPathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?:^|/)overlays/([^/]+)/`),
	regexp.MustCompile(`(?:^|/)(?:env|environments)/([^/]+)/`),
	regexp.MustCompile(`(?:^|/)inventory/([^/.]+)(?:\.[^/]+)?$`),
	regexp.MustCompile(`(?:^|/)group_vars/([^/.]+)(?:\.[^/]+)?$`),
}

const workloadMaterializationMinConfidence = 0.82

// WorkloadCandidate holds one candidate row for workload projection. This is
// the Go equivalent of the Python candidate_rows dict produced by
// _load_candidate_rows.
type WorkloadCandidate struct {
	RepoID           string
	RepoName         string
	WorkloadName     string
	ResourceKinds    []string
	Namespaces       []string
	DeploymentRepoID string
	// DeploymentRepoIDs preserves all deployment/config repositories that
	// source this workload. DeploymentRepoID remains the compatibility primary.
	DeploymentRepoIDs   []string
	ProvisioningRepoIDs []string
	// ProvisioningEvidenceKinds keeps per-provisioning-repo evidence so
	// dependency infrastructure does not become runtime truth by default.
	ProvisioningEvidenceKinds map[string][]string
	Classification            string
	Confidence                float64
	Provenance                []string
	APIEndpoints              []APIEndpointSignal
}

// APIEndpointSignal is source evidence for one externally visible API route
// detected from parsed framework semantics or API specification files.
type APIEndpointSignal struct {
	Path         string
	Methods      []string
	OperationIDs []string
	SourceKinds  []string
	SourcePaths  []string
	SpecVersions []string
	APIVersions  []string
}

// ProjectionStats tracks counts produced during projection row building.
type ProjectionStats struct {
	Workloads         int
	Instances         int
	DeploymentSources int
	Endpoints         int
}

// WorkloadRow is one canonical workload upsert payload.
type WorkloadRow struct {
	RepoID         string
	WorkloadID     string
	WorkloadKind   string
	WorkloadName   string
	Classification string
	Confidence     float64
	Provenance     []string
}

// InstanceRow is one canonical workload instance upsert payload.
type InstanceRow struct {
	Environment    string
	InstanceID     string
	RepoID         string
	WorkloadID     string
	WorkloadKind   string
	WorkloadName   string
	Classification string
	Confidence     float64
	Provenance     []string
}

// DeploymentSourceRow is one canonical deployment source edge payload.
type DeploymentSourceRow struct {
	DeploymentRepoID string
	Environment      string
	InstanceID       string
	WorkloadName     string
	Confidence       float64
	Provenance       []string
}

// RuntimePlatformRow is one canonical runtime platform upsert payload.
type RuntimePlatformRow struct {
	Environment      string
	Confidence       float64
	InstanceID       string
	PlatformID       string
	PlatformKind     string
	PlatformLocator  string
	PlatformName     string
	PlatformProvider string
	PlatformRegion   string
	RepoID           string
}

// APIEndpointRow is one canonical Endpoint graph upsert payload.
type APIEndpointRow struct {
	EndpointID   string
	RepoID       string
	WorkloadID   string
	WorkloadName string
	Path         string
	Methods      []string
	OperationIDs []string
	SourceKinds  []string
	SourcePaths  []string
	SpecVersions []string
	APIVersions  []string
}

// RepoDescriptor maps a repository to its inferred workload identity.
type RepoDescriptor struct {
	RepoID     string
	RepoName   string
	WorkloadID string
}

// ProjectionResult holds all outputs from BuildProjectionRows.
type ProjectionResult struct {
	// ScopeID and GenerationID identify the acceptance unit that produced
	// these rows. The handler stamps them from its intent so the
	// materializer can write them onto Workload, WorkloadInstance, and
	// Endpoint nodes, making every node addressable by generation for
	// retract and rebuild (#5385 section 1.2).
	ScopeID              string
	GenerationID         string
	Stats                ProjectionStats
	WorkloadRows         []WorkloadRow
	InstanceRows         []InstanceRow
	DeploymentSourceRows []DeploymentSourceRow
	RuntimePlatformRows  []RuntimePlatformRow
	EndpointRows         []APIEndpointRow
	RepoDescriptors      []RepoDescriptor
}

// InferWorkloadKind infers a workload kind from its name and matched runtime
// resource kinds. Name-based inference takes precedence over resource kinds.
func InferWorkloadKind(name string, resourceKinds []string) string {
	normalized := strings.ToLower(name)
	if strings.Contains(normalized, "cron") {
		return "cronjob"
	}
	if strings.Contains(normalized, "worker") {
		return "worker"
	}
	if strings.Contains(normalized, "consumer") {
		return "consumer"
	}
	if strings.Contains(normalized, "batch") {
		return "batch"
	}
	return "service"
}

// InferWorkloadClassification groups candidates into broad materialization
// classes. Only service and job classifications are allowed to become
// canonical workloads in Wave 1B to avoid weak controller signals creating
// false-positive graph truth.
func InferWorkloadClassification(candidate WorkloadCandidate) string {
	if hasAnyResourceKind(candidate.ResourceKinds, "job", "cronjob") {
		return "job"
	}
	if hasServiceClassificationSignals(candidate) {
		return "service"
	}
	if HasProvenance(candidate.Provenance, "cloudformation_template") {
		return "infrastructure"
	}
	if HasProvenance(candidate.Provenance, "argocd_application", "jenkins_pipeline", "github_actions_workflow", helmChartRepositoryProvenance) {
		return "utility"
	}
	return "service"
}

func hasServiceClassificationSignals(candidate WorkloadCandidate) bool {
	return HasProvenance(
		candidate.Provenance,
		"argocd_application_source",
		"argocd_applicationset_deploy_source",
		"argocd_applicationset_template_source",
		"kustomize_resource",
		"helm_deployment",
		"dockerfile_runtime",
		"docker_compose_runtime",
	) || hasAnyResourceKind(
		candidate.ResourceKinds,
		"deployment",
		"service",
		"statefulset",
		"daemonset",
	)
}

// ExtractOverlayEnvironments extracts environment names from repo-relative
// deployment/config paths using bounded family-specific path conventions.
func ExtractOverlayEnvironments(paths []string) []string {
	seen := make(map[string]struct{})
	var environments []string
	for _, raw := range paths {
		for _, pattern := range environmentPathPatterns {
			match := pattern.FindStringSubmatch(raw)
			if match == nil {
				continue
			}
			env := strings.TrimSpace(match[1])
			if env == "" {
				continue
			}
			env = environment.Canonical(env)
			if _, ok := seen[env]; ok {
				break
			}
			seen[env] = struct{}{}
			environments = append(environments, env)
			break
		}
	}
	return environments
}

// BuildProjectionRows builds batched projection payloads from workload
// candidates. This is the Go equivalent of Python's build_projection_rows.
func BuildProjectionRows(
	candidates []WorkloadCandidate,
	deploymentEnvironments map[string][]string,
) *ProjectionResult {
	// Nil tally: this wrapper serves tests and read-only rebuilds; the write
	// path counts through its own tally so a drop is emitted exactly once.
	return BuildProjectionRowsWithInfrastructurePlatforms(candidates, deploymentEnvironments, nil, nil)
}

// BuildProjectionRowsWithInfrastructurePlatforms builds batched projection
// payloads and augments workload instances with provisioned infrastructure
// platforms when resolved infrastructure evidence is unambiguous.
func BuildProjectionRowsWithInfrastructurePlatforms(
	candidates []WorkloadCandidate,
	deploymentEnvironments map[string][]string,
	infrastructurePlatforms map[string][]cloud.InfrastructurePlatformRow,
	tally *workloadid.RejectionTally,
) *ProjectionResult {
	result := &ProjectionResult{}
	seenWorkloads := make(map[string]struct{})
	seenInstances := make(map[string]struct{})
	seenDeploymentSources := make(map[string]struct{})
	seenRuntimePlatforms := make(map[string]struct{})
	seenEndpoints := make(map[string]int)

	for _, candidate := range candidates {
		if candidate.RepoID == "" {
			// No repository segment: no scoped identity is mintable.
			tally.Note(workloadid.RejectionBlankSegment)
			continue
		}
		if candidate.RepoName == "" {
			continue
		}
		workloadName := CandidateWorkloadName(candidate)
		if workloadName == "" {
			tally.Note(workloadid.RejectionBlankSegment)
			continue
		}
		confidence := NormalizedCandidateConfidence(candidate.Confidence)
		if confidence < workloadMaterializationMinConfidence {
			continue
		}
		classification := candidate.Classification
		if classification == "" {
			classification = InferWorkloadClassification(candidate)
		}
		if !isMaterializableWorkloadClassification(classification) {
			continue
		}

		workloadID := workloadid.NewWorkloadID(candidate.RepoID, workloadName).String()
		if workloadID == "" {
			// Repo and name are non-blank here, so the constructor refused
			// a colon in the name. The descriptor and rows below must not
			// carry an empty id: emitting them would key a shared edge row
			// and a bare node every colon-bearing candidate collapses
			// onto, so the candidate is dropped fail-closed (#5385).
			tally.Note(workloadid.ClassifyWorkloadRejection(candidate.RepoID, workloadName))
			continue
		}
		workloadKind := InferWorkloadKind(workloadName, candidate.ResourceKinds)
		provenance := append([]string(nil), candidate.Provenance...)

		result.RepoDescriptors = append(result.RepoDescriptors, RepoDescriptor{
			RepoID:     candidate.RepoID,
			RepoName:   candidate.RepoName,
			WorkloadID: workloadID,
		})

		if _, ok := seenWorkloads[workloadID]; !ok {
			seenWorkloads[workloadID] = struct{}{}
			result.WorkloadRows = append(result.WorkloadRows, WorkloadRow{
				RepoID:         candidate.RepoID,
				WorkloadID:     workloadID,
				WorkloadKind:   workloadKind,
				WorkloadName:   workloadName,
				Classification: classification,
				Confidence:     confidence,
				Provenance:     provenance,
			})
			result.Stats.Workloads++
		}
		addAPIEndpointRows(result, candidate, workloadID, workloadName, seenEndpoints)

		// Resolve environments: deployment overlay environments first (by
		// deployment repo when linked, otherwise source repo), then namespace
		// fallback.
		deploymentRepoIDs := CandidateDeploymentRepoIDs(candidate)
		var environments []string
		if len(deploymentRepoIDs) > 0 {
			for _, deploymentRepoID := range deploymentRepoIDs {
				environments = append(environments, deploymentEnvironments[deploymentRepoID]...)
			}
			environments = uniqueSortedStrings(environments)
		} else {
			environments = deploymentEnvironments[candidate.RepoID]
		}
		if len(environments) == 0 {
			for _, ns := range candidate.Namespaces {
				if environment := namespaceEnvironmentFallback(ns); environment != "" {
					environments = append(environments, environment)
				}
			}
		}
		platformKind := inferCandidateRuntimePlatformKind(candidate)

		for _, environment := range environments {
			instanceID := workloadid.NewWorkloadInstanceID(candidate.RepoID, workloadName, environment).String()
			if instanceID == "" {
				// A blank environment yields the empty id rather than a
				// bare-prefix identifier; emitting it would MERGE every
				// affected candidate onto one shared node, so the row is
				// dropped instead (#6580 P1). Unreachable on production
				// inputs (environments arrive Canonicalized and gated),
				// hence outside the byte-identity proof. Counted either
				// way: a drop is counted, never silent (#5385).
				tally.Note(workloadid.ClassifyInstanceRejection(candidate.RepoID, workloadName, environment))
				continue
			}

			if _, ok := seenInstances[instanceID]; !ok {
				seenInstances[instanceID] = struct{}{}
				result.InstanceRows = append(result.InstanceRows, InstanceRow{
					Environment:    environment,
					InstanceID:     instanceID,
					RepoID:         candidate.RepoID,
					WorkloadID:     workloadID,
					WorkloadKind:   workloadKind,
					WorkloadName:   workloadName,
					Classification: classification,
					Confidence:     confidence,
					Provenance:     provenance,
				})
				result.Stats.Instances++
			}

			for _, deploymentRepoID := range deploymentRepoIDs {
				if !deploymentRepoHasEnvironment(deploymentEnvironments, deploymentRepoID, environment) {
					continue
				}
				dsKey := instanceID + "|" + deploymentRepoID
				if _, ok := seenDeploymentSources[dsKey]; ok {
					continue
				}
				seenDeploymentSources[dsKey] = struct{}{}
				result.DeploymentSourceRows = append(result.DeploymentSourceRows, DeploymentSourceRow{
					DeploymentRepoID: deploymentRepoID,
					Environment:      environment,
					InstanceID:       instanceID,
					WorkloadName:     workloadName,
					Confidence:       confidence,
					Provenance:       provenance,
				})
				result.Stats.DeploymentSources++
			}

			if platformKind == "" {
				continue
			}
			platformID := cloud.CanonicalPlatformID(cloud.CanonicalPlatformInput{
				Kind:        platformKind,
				Name:        environment,
				Environment: environment,
			})
			if platformID == "" {
				continue
			}
			rpKey := instanceID + "|" + platformID
			if _, ok := seenRuntimePlatforms[rpKey]; ok {
				continue
			}
			seenRuntimePlatforms[rpKey] = struct{}{}
			result.RuntimePlatformRows = append(result.RuntimePlatformRows, RuntimePlatformRow{
				Environment:  environment,
				Confidence:   confidence,
				InstanceID:   instanceID,
				PlatformID:   platformID,
				PlatformKind: platformKind,
				PlatformName: environment,
				RepoID:       candidate.RepoID,
			})
		}
		for _, row := range provisionedRuntimePlatformRows(
			candidate,
			workloadName,
			confidence,
			deploymentEnvironments,
			infrastructurePlatforms,
			tally,
		) {
			if _, ok := seenInstances[row.InstanceID]; !ok {
				seenInstances[row.InstanceID] = struct{}{}
				result.InstanceRows = append(result.InstanceRows, InstanceRow{
					Environment:    row.Environment,
					InstanceID:     row.InstanceID,
					RepoID:         candidate.RepoID,
					WorkloadID:     workloadID,
					WorkloadKind:   workloadKind,
					WorkloadName:   workloadName,
					Classification: classification,
					Confidence:     confidence,
					Provenance:     provenance,
				})
				result.Stats.Instances++
			}
			rpKey := row.InstanceID + "|" + row.PlatformID
			if _, ok := seenRuntimePlatforms[rpKey]; ok {
				continue
			}
			seenRuntimePlatforms[rpKey] = struct{}{}
			result.RuntimePlatformRows = append(result.RuntimePlatformRows, row)
		}
	}

	return result
}
