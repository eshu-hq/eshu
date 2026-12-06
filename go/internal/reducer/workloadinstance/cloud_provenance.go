// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workloadinstance

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const (
	// ProvenanceEvidenceSource identifies WorkloadInstance nodes and
	// INSTANCE_OF edges materialized directly from runtime/IaC provenance in
	// workload_cloud_relationship_materialization (distinct from repository
	// workload materialization's "reducer/workloads").
	ProvenanceEvidenceSource = "reducer/workload-cloud-relationship"

	// appliedAsEdgeType mirrors #12219's APPLIED_AS relationship type without
	// embedding an unregistered edge literal inside Cypher before #12219 merges;
	// replace with string(edgetype.AppliedAs) on rebase.
	appliedAsEdgeType = "APPLIED_AS"

	provenanceMaterializationConfidence = 0.9
	defaultProvenanceBatchSize          = 500
)

// ProvenanceSourceKind names which provenance chain(s) linked a CloudResource
// to a Workload.
type ProvenanceSourceKind string

// ProvenanceSourceKind enumerates which exact provenance chain(s) resolved a
// CloudResource to a defining Workload.
const (
	// ProvenanceSourceImageBuiltFrom resolved only via RUNS_IMAGE/UsesImage -> BUILT_FROM.
	ProvenanceSourceImageBuiltFrom ProvenanceSourceKind = "image_built_from"
	// ProvenanceSourceAppliedState resolved only via APPLIED_AS <- MATCHES_STATE.
	ProvenanceSourceAppliedState ProvenanceSourceKind = "applied_state"
	// ProvenanceSourceImageAndApplied resolved via both image and applied-state chains.
	ProvenanceSourceImageAndApplied ProvenanceSourceKind = "image_and_applied"
)

// ProvenanceTarget asks ProvenanceWorkloadLookup to resolve a target
// CloudResource UID (plus any corroborating running-task CloudResource UIDs
// carrying RUNS_IMAGE edges) to candidate defining Workloads.
type ProvenanceTarget struct {
	CloudResourceUID string
	ImageAnchorUIDs  []string
}

// ProvenanceCandidateWorkload is one distinct defining Workload reachable from
// a CloudResource's exact image-provenance or Terraform applied-state chain.
// ExistingEnvironments lists every materialized WorkloadInstance environment on
// the graph for the Workload, while ProvenanceEnvironments lists the subset
// owned by ProvenanceEvidenceSource so non-provenance instances are never
// overwritten and provenance instances remain protected across rescans.
type ProvenanceCandidateWorkload struct {
	WorkloadID             string
	WorkloadName           string
	WorkloadKind           string
	Classification         string
	RepoID                 string
	ConfigEnvironment      string
	ConfigEnvConflict      bool
	ExistingEnvironments   []string
	ProvenanceEnvironments []string
	Source                 ProvenanceSourceKind
}

// ProvenanceWorkloadLookup resolves corroborated ECS services and Lambda
// functions to candidate defining Workloads across canonical graph chains.
type ProvenanceWorkloadLookup interface {
	LookupProvenanceWorkloads(ctx context.Context, targets []ProvenanceTarget) (map[string][]ProvenanceCandidateWorkload, error)
}

// GraphProvenanceWorkloadLookup queries Neo4j / NornicDB using indexed
// CloudResource.uid anchors across RUNS_IMAGE -> BUILT_FROM,
// AWS_lambda_function_uses_image -> BUILT_FROM, and APPLIED_AS <- MATCHES_STATE.
type GraphProvenanceWorkloadLookup struct {
	Graph GraphQueryRunner
}

const provenanceRunsImageBuiltFromCypher = `UNWIND $targets AS target
MATCH (cr:CloudResource {uid: target.image_uid})-[:RUNS_IMAGE]->(:ContainerImage)-[:BUILT_FROM]->(repo:Repository)-[:DEFINES]->(w:Workload)
RETURN DISTINCT target.cloud_uid AS target_cloud_uid,
       w.id AS res_workload_id,
       COALESCE(w.name, '') AS res_workload_name,
       COALESCE(w.kind, '') AS res_workload_kind,
       COALESCE(w.classification, '') AS res_classification,
       COALESCE(w.repo_id, repo.id) AS res_repo_id`

const provenanceLambdaImageBuiltFromCypher = `UNWIND $targets AS target
MATCH (cr:CloudResource {uid: target.image_uid})-[:AWS_lambda_function_uses_image]->(:ContainerImage)-[:BUILT_FROM]->(repo:Repository)-[:DEFINES]->(w:Workload)
RETURN DISTINCT target.cloud_uid AS target_cloud_uid,
       w.id AS res_workload_id,
       COALESCE(w.name, '') AS res_workload_name,
       COALESCE(w.kind, '') AS res_workload_kind,
       COALESCE(w.classification, '') AS res_classification,
       COALESCE(w.repo_id, repo.id) AS res_repo_id`

const provenanceAppliedStateConfigCypher = `UNWIND $targets AS target
MATCH (cr:CloudResource {uid: target.cloud_uid})<-[applied]-(s:TerraformStateResource)<-[:MATCHES_STATE]-(c:TerraformResource)
WHERE type(applied) = $applied_as_edge_type
MATCH (repo:Repository {id: c.repo_id})-[:DEFINES]->(w:Workload)
RETURN DISTINCT target.cloud_uid AS target_cloud_uid,
       w.id AS res_workload_id,
       COALESCE(w.name, '') AS res_workload_name,
       COALESCE(w.kind, '') AS res_workload_kind,
       COALESCE(w.classification, '') AS res_classification,
       COALESCE(w.repo_id, repo.id) AS res_repo_id,
       COALESCE(c.environment, '') AS res_config_environment`

const provenanceExistingInstancesCypher = `UNWIND $workload_ids AS wid
MATCH (w:Workload {id: wid})<-[:INSTANCE_OF]-(i:WorkloadInstance)
RETURN DISTINCT w.id AS res_workload_id,
       COALESCE(i.environment, '') AS res_environment,
       COALESCE(i.evidence_source, '') AS res_evidence_source`

type workloadAccumulator struct {
	workloadID     string
	workloadName   string
	workloadKind   string
	classification string
	repoID         string
	hasImage       bool
	hasApplied     bool
	configEnvs     map[string]struct{}
}

// LookupProvenanceWorkloads queries exact image provenance and applied-state
// config chains for every requested target CloudResource.
func (l GraphProvenanceWorkloadLookup) LookupProvenanceWorkloads(
	ctx context.Context,
	targets []ProvenanceTarget,
) (map[string][]ProvenanceCandidateWorkload, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	if l.Graph == nil {
		return nil, fmt.Errorf("provenance workload lookup requires graph query runner")
	}

	imageParams, appliedParams := buildProvenanceQueryParams(targets)
	byCloudUID := make(map[string]map[string]*workloadAccumulator, len(targets))

	if len(imageParams) > 0 {
		for _, spec := range []struct {
			name   string
			cypher string
		}{
			{name: "RUNS_IMAGE->BUILT_FROM", cypher: provenanceRunsImageBuiltFromCypher},
			{name: "AWS_lambda_function_uses_image->BUILT_FROM", cypher: provenanceLambdaImageBuiltFromCypher},
		} {
			rows, err := l.Graph.Run(ctx, spec.cypher, map[string]any{"targets": imageParams})
			if err != nil {
				return nil, fmt.Errorf("query provenance %s workloads: %w", spec.name, err)
			}
			foldProvenanceRows(byCloudUID, rows, ProvenanceSourceImageBuiltFrom)
		}
	}

	if len(appliedParams) > 0 {
		rows, err := l.Graph.Run(ctx, provenanceAppliedStateConfigCypher, map[string]any{
			"targets":              appliedParams,
			"applied_as_edge_type": appliedAsEdgeType,
		})
		if err != nil {
			return nil, fmt.Errorf("query provenance APPLIED_AS<-MATCHES_STATE workloads: %w", err)
		}
		foldProvenanceRows(byCloudUID, rows, ProvenanceSourceAppliedState)
	}

	if len(byCloudUID) == 0 {
		return nil, nil
	}

	workloadIDs := collectDistinctAccumulatorWorkloadIDs(byCloudUID)
	existingEnvs := make(map[string][]string, len(workloadIDs))
	provenanceEnvs := make(map[string][]string, len(workloadIDs))
	if len(workloadIDs) > 0 {
		instRows, err := l.Graph.Run(ctx, provenanceExistingInstancesCypher, map[string]any{"workload_ids": workloadIDs})
		if err != nil {
			return nil, fmt.Errorf("query existing workload instances for provenance: %w", err)
		}
		envSets := make(map[string]map[string]struct{}, len(workloadIDs))
		provEnvSets := make(map[string]map[string]struct{}, len(workloadIDs))
		for _, row := range instRows {
			wid := rowString(row["res_workload_id"])
			env := rowString(row["res_environment"])
			if wid == "" || env == "" {
				continue
			}
			addEnvSetEntry(envSets, wid, env)
			if rowString(row["res_evidence_source"]) == ProvenanceEvidenceSource {
				addEnvSetEntry(provEnvSets, wid, env)
			}
		}
		for wid, set := range envSets {
			existingEnvs[wid] = sortedMapKeys(set)
		}
		for wid, set := range provEnvSets {
			provenanceEnvs[wid] = sortedMapKeys(set)
		}
	}

	out := make(map[string][]ProvenanceCandidateWorkload, len(byCloudUID))
	for cloudUID, accMap := range byCloudUID {
		cands := make([]ProvenanceCandidateWorkload, 0, len(accMap))
		for _, acc := range accMap {
			source := acc.sourceKind()
			configEnv := ""
			conflict := len(acc.configEnvs) > 1
			if len(acc.configEnvs) == 1 {
				for env := range acc.configEnvs {
					configEnv = env
				}
			}
			cands = append(cands, ProvenanceCandidateWorkload{
				WorkloadID:             acc.workloadID,
				WorkloadName:           acc.workloadName,
				WorkloadKind:           acc.workloadKind,
				Classification:         acc.classification,
				RepoID:                 acc.repoID,
				ConfigEnvironment:      configEnv,
				ConfigEnvConflict:      conflict,
				ExistingEnvironments:   append([]string(nil), existingEnvs[acc.workloadID]...),
				ProvenanceEnvironments: append([]string(nil), provenanceEnvs[acc.workloadID]...),
				Source:                 source,
			})
		}
		sort.Slice(cands, func(i, j int) bool {
			return cands[i].WorkloadID < cands[j].WorkloadID
		})
		out[cloudUID] = cands
	}
	return out, nil
}

func buildProvenanceQueryParams(targets []ProvenanceTarget) (imageParams, appliedParams []map[string]any) {
	seenCloud := make(map[string]struct{}, len(targets))
	seenImagePairs := make(map[string]struct{}, len(targets))
	cloudUIDs := make([]string, 0, len(targets))
	targetByCloud := make(map[string][]string, len(targets))

	for _, target := range targets {
		cloudUID := strings.TrimSpace(target.CloudResourceUID)
		if cloudUID == "" {
			continue
		}
		if _, ok := seenCloud[cloudUID]; !ok {
			seenCloud[cloudUID] = struct{}{}
			cloudUIDs = append(cloudUIDs, cloudUID)
		}
		for _, anchor := range target.ImageAnchorUIDs {
			trimmed := strings.TrimSpace(anchor)
			if trimmed == "" {
				continue
			}
			pair := cloudUID + "\x00" + trimmed
			if _, dup := seenImagePairs[pair]; dup {
				continue
			}
			seenImagePairs[pair] = struct{}{}
			targetByCloud[cloudUID] = append(targetByCloud[cloudUID], trimmed)
		}
	}
	sort.Strings(cloudUIDs)

	appliedParams = make([]map[string]any, 0, len(cloudUIDs))
	for _, cloudUID := range cloudUIDs {
		appliedParams = append(appliedParams, map[string]any{"cloud_uid": cloudUID})
		anchors := targetByCloud[cloudUID]
		sort.Strings(anchors)
		for _, anchor := range anchors {
			imageParams = append(imageParams, map[string]any{
				"cloud_uid": cloudUID,
				"image_uid": anchor,
			})
		}
	}
	return imageParams, appliedParams
}

func foldProvenanceRows(
	byCloudUID map[string]map[string]*workloadAccumulator,
	rows []map[string]any,
	source ProvenanceSourceKind,
) {
	for _, row := range rows {
		cloudUID := rowString(row["target_cloud_uid"])
		workloadID := rowString(row["res_workload_id"])
		if cloudUID == "" || workloadID == "" {
			continue
		}
		perCloud := byCloudUID[cloudUID]
		if perCloud == nil {
			perCloud = make(map[string]*workloadAccumulator)
			byCloudUID[cloudUID] = perCloud
		}
		acc := perCloud[workloadID]
		if acc == nil {
			acc = &workloadAccumulator{
				workloadID:     workloadID,
				workloadName:   rowString(row["res_workload_name"]),
				workloadKind:   rowString(row["res_workload_kind"]),
				classification: rowString(row["res_classification"]),
				repoID:         rowString(row["res_repo_id"]),
				configEnvs:     make(map[string]struct{}),
			}
			perCloud[workloadID] = acc
		}
		switch source {
		case ProvenanceSourceImageBuiltFrom:
			acc.hasImage = true
		case ProvenanceSourceAppliedState:
			acc.hasApplied = true
			if env := rowString(row["res_config_environment"]); env != "" {
				acc.configEnvs[env] = struct{}{}
			}
		case ProvenanceSourceImageAndApplied:
			acc.hasImage = true
			acc.hasApplied = true
			if env := rowString(row["res_config_environment"]); env != "" {
				acc.configEnvs[env] = struct{}{}
			}
		}
	}
}

func (a *workloadAccumulator) sourceKind() ProvenanceSourceKind {
	if a.hasImage && a.hasApplied {
		return ProvenanceSourceImageAndApplied
	}
	if a.hasApplied {
		return ProvenanceSourceAppliedState
	}
	return ProvenanceSourceImageBuiltFrom
}

func collectDistinctAccumulatorWorkloadIDs(byCloudUID map[string]map[string]*workloadAccumulator) []string {
	set := make(map[string]struct{})
	for _, perCloud := range byCloudUID {
		for wid := range perCloud {
			set[wid] = struct{}{}
		}
	}
	return sortedMapKeys(set)
}

func addEnvSetEntry(envSets map[string]map[string]struct{}, wid, env string) {
	set := envSets[wid]
	if set == nil {
		set = make(map[string]struct{})
		envSets[wid] = set
	}
	set[env] = struct{}{}
}

func sortedMapKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func rowString(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}
