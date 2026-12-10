// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"strings"
)

const (
	defaultGraphBatchSize = 500
	defaultGraphRowLimit  = 10_000
)

const lookupExistingOCIReposCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (oci:OciRegistryRepository {uid: requested_oci_uid})
RETURN oci.uid AS oci_repo_uid`

const lookupOCIRepoBuiltFromCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (img:ContainerImage)
WHERE img.repository_id = requested_oci_uid
MATCH (img)-[:BUILT_FROM]->(r:Repository)
RETURN DISTINCT img.repository_id AS oci_repo_uid,
       r.id AS repo_id
LIMIT $limit`

const lookupLambdaImageBuiltFromCypher = `UNWIND $lambda_uids AS requested_lambda_uid
MATCH (cr:CloudResource {uid: requested_lambda_uid})-[:AWS_lambda_function_uses_image]->(img:ContainerImage)-[:BUILT_FROM]->(r:Repository)
RETURN DISTINCT cr.uid AS lambda_uid,
       r.id AS repo_id,
       coalesce(img.digest, '') AS image_digest,
       coalesce(img.uid, '') AS image_uid,
       coalesce(img.repository_id, '') AS image_repository_id
LIMIT $limit`

const lookupIaCStateMatchedCypher = `UNWIND $resource_uids AS requested_resource_uid
MATCH (tsr:TerraformStateResource)-[:APPLIED_AS]->(cr:CloudResource {uid: requested_resource_uid})
MATCH (tr:TerraformResource)-[:MATCHES_STATE]->(tsr)
WHERE coalesce(tr.repo_id, '') <> ''
RETURN DISTINCT cr.uid AS resource_uid,
       tr.repo_id AS repo_id,
       coalesce(cr.arn, cr.name, '') AS match_key
LIMIT $limit`

const lookupTerraformResourceByNameCypher = `UNWIND $match_names AS requested_name
MATCH (tr:TerraformResource {name: requested_name})
WHERE coalesce(tr.repo_id, '') <> ''
RETURN DISTINCT requested_name AS match_name,
       tr.repo_id AS repo_id
LIMIT $limit`

const lookupCloudFormationResourceByNameCypher = `UNWIND $match_names AS requested_name
MATCH (cf:CloudFormationResource {name: requested_name})
WHERE coalesce(cf.repo_id, '') <> ''
RETURN DISTINCT requested_name AS match_name,
       cf.repo_id AS repo_id
LIMIT $limit`

const lookupGitOpsECRBridgesCypher = `UNWIND $oci_repo_uids AS requested_oci_uid
MATCH (img:ContainerImage)
WHERE img.repository_id = requested_oci_uid
MATCH (kw:KubernetesWorkload)-[:RUNS_IMAGE]->(img)
MATCH (app:KubernetesGitOpsApplication)-[:SYNCS_RESOURCE]->(kw)
MATCH (app)-[:DEPLOYS_FROM]->(r:Repository)
RETURN DISTINCT requested_oci_uid AS oci_repo_uid,
       coalesce(app.uid, '') AS app_uid,
       r.id AS repo_id
LIMIT $limit`

const lookupWorkloadUsesCypher = `UNWIND $resource_uids AS requested_resource_uid
MATCH (wi:WorkloadInstance)-[:USES]->(cr:CloudResource {uid: requested_resource_uid})
MATCH (wi)-[:INSTANCE_OF]->(w:Workload)
MATCH (r:Repository)-[:DEFINES]->(w)
RETURN DISTINCT cr.uid AS resource_uid,
       r.id AS repo_id
LIMIT $limit`

const lookupGitOpsRepoProfilesCypher = `UNWIND $repo_ids AS requested_repo_id
MATCH (app:KubernetesGitOpsApplication)-[:DEPLOYS_FROM]->(r:Repository {id: requested_repo_id})
OPTIONAL MATCH (app)-[:SYNCS_RESOURCE]->(kw:KubernetesWorkload)-[:RUNS_IMAGE]->(img:ContainerImage)
OPTIONAL MATCH (img)-[:BUILT_FROM]->(br:Repository)
RETURN requested_repo_id AS repo_id,
       coalesce(app.uid, '') AS app_uid,
       coalesce(img.repository_id, '') AS image_repository_id,
       coalesce(br.id, '') AS built_from_repo_id
LIMIT $limit`

// Neo4jEvidenceReader loads bounded graph evidence for derived ownership
// correlation using indexed UNWIND queries.
type Neo4jEvidenceReader struct {
	Graph     GraphQueryRunner
	BatchSize int
	RowLimit  int
}

// LoadEvidence executes bounded graph reads for the requested ECR and Lambda
// targets and returns a deterministic GraphEvidenceSnapshot.
func (r Neo4jEvidenceReader) LoadEvidence(
	ctx context.Context,
	req GraphEvidenceRequest,
) (GraphEvidenceSnapshot, error) {
	snapshot := GraphEvidenceSnapshot{
		ExistingOCIRepoUIDs:       make(map[string]struct{}),
		OCIRepoBuiltFrom:          make(map[string][]string),
		LambdaBuiltFrom:           make(map[string][]LambdaImageBuiltFrom),
		IaCByResourceUID:          make(map[string][]IaCDeclaration),
		IaCByMatchName:            make(map[string][]IaCDeclaration),
		GitOpsECRBridges:          make(map[string][]GitOpsImageBridge),
		WorkloadUsesByResourceUID: make(map[string][]string),
		GitOpsRepoProfiles:        make(map[string]GitOpsRepoProfile),
	}
	if r.Graph == nil {
		return snapshot, nil
	}

	batchSize := r.BatchSize
	if batchSize <= 0 {
		batchSize = defaultGraphBatchSize
	}
	rowLimit := r.RowLimit
	if rowLimit <= 0 {
		rowLimit = defaultGraphRowLimit
	}

	if err := r.loadOCIRepoEvidence(ctx, req.OCIRepoUIDs, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadLambdaBuiltFrom(ctx, req.LambdaUIDs, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadIaCEvidence(ctx, req.ResourceUIDs, req.IaCMatchNames, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	candidateGitOpsRepos, err := r.loadGitOpsAndWorkloadBridges(ctx, req.OCIRepoUIDs, req.ResourceUIDs, batchSize, rowLimit, &snapshot)
	if err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadGitOpsRepoProfiles(ctx, candidateGitOpsRepos, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	return snapshot, nil
}

func (r Neo4jEvidenceReader) loadOCIRepoEvidence(
	ctx context.Context,
	ociUIDs []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(ociUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupExistingOCIReposCypher, map[string]any{"oci_repo_uids": batch})
		if err != nil {
			return fmt.Errorf("lookup existing oci registry repositories: %w", err)
		}
		for _, rec := range rows {
			if uid := strField(rec, "oci_repo_uid"); uid != "" {
				snapshot.ExistingOCIRepoUIDs[uid] = struct{}{}
			}
		}

		bfRows, err := r.Graph.Run(ctx, lookupOCIRepoBuiltFromCypher, map[string]any{
			"oci_repo_uids": batch,
			"limit":         rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup oci repo exact built_from: %w", err)
		}
		for _, rec := range bfRows {
			ociUID := strField(rec, "oci_repo_uid")
			repoID := strField(rec, "repo_id")
			if ociUID != "" && repoID != "" {
				snapshot.OCIRepoBuiltFrom[ociUID] = append(snapshot.OCIRepoBuiltFrom[ociUID], repoID)
			}
		}
	}
	for k, v := range snapshot.OCIRepoBuiltFrom {
		snapshot.OCIRepoBuiltFrom[k] = uniqueSortedStrings(v)
	}
	return nil
}

func (r Neo4jEvidenceReader) loadLambdaBuiltFrom(
	ctx context.Context,
	lambdaUIDs []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(lambdaUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupLambdaImageBuiltFromCypher, map[string]any{
			"lambda_uids": batch,
			"limit":       rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup lambda image built_from: %w", err)
		}
		for _, rec := range rows {
			uid := strField(rec, "lambda_uid")
			if uid == "" {
				continue
			}
			snapshot.LambdaBuiltFrom[uid] = append(snapshot.LambdaBuiltFrom[uid], LambdaImageBuiltFrom{
				LambdaUID:         uid,
				RepositoryID:      strField(rec, "repo_id"),
				ImageDigest:       strField(rec, "image_digest"),
				ImageUID:          strField(rec, "image_uid"),
				ImageRepositoryID: strField(rec, "image_repository_id"),
			})
		}
	}
	return nil
}

func (r Neo4jEvidenceReader) loadIaCEvidence(
	ctx context.Context,
	resourceUIDs []string,
	matchNames []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(resourceUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupIaCStateMatchedCypher, map[string]any{
			"resource_uids": batch,
			"limit":         rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup state-matched terraform resources: %w", err)
		}
		for _, rec := range rows {
			uid := strField(rec, "resource_uid")
			repoID := strField(rec, "repo_id")
			if uid != "" && repoID != "" {
				snapshot.IaCByResourceUID[uid] = append(snapshot.IaCByResourceUID[uid], IaCDeclaration{
					ResourceUID:  uid,
					RepositoryID: repoID,
					MatchKey:     strField(rec, "match_key"),
					SourceKind:   "terraform_state_match",
				})
			}
		}
	}
	for _, batch := range chunkStrings(matchNames, batchSize) {
		tfRows, err := r.Graph.Run(ctx, lookupTerraformResourceByNameCypher, map[string]any{
			"match_names": batch,
			"limit":       rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup terraform resource declarations: %w", err)
		}
		for _, rec := range tfRows {
			name := strField(rec, "match_name")
			repoID := strField(rec, "repo_id")
			if name != "" && repoID != "" {
				snapshot.IaCByMatchName[name] = append(snapshot.IaCByMatchName[name], IaCDeclaration{
					MatchName:    name,
					RepositoryID: repoID,
					MatchKey:     name,
					SourceKind:   "terraform_resource",
				})
			}
		}

		cfRows, err := r.Graph.Run(ctx, lookupCloudFormationResourceByNameCypher, map[string]any{
			"match_names": batch,
			"limit":       rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup cloudformation resource declarations: %w", err)
		}
		for _, rec := range cfRows {
			name := strField(rec, "match_name")
			repoID := strField(rec, "repo_id")
			if name != "" && repoID != "" {
				snapshot.IaCByMatchName[name] = append(snapshot.IaCByMatchName[name], IaCDeclaration{
					MatchName:    name,
					RepositoryID: repoID,
					MatchKey:     name,
					SourceKind:   "cloudformation_resource",
				})
			}
		}
	}
	return nil
}

func (r Neo4jEvidenceReader) loadGitOpsAndWorkloadBridges(
	ctx context.Context,
	ociUIDs []string,
	resourceUIDs []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) ([]string, error) {
	candidateRepos := make(map[string]struct{})

	for _, batch := range chunkStrings(ociUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupGitOpsECRBridgesCypher, map[string]any{
			"oci_repo_uids": batch,
			"limit":         rowLimit,
		})
		if err != nil {
			return nil, fmt.Errorf("lookup gitops ecr image bridges: %w", err)
		}
		for _, rec := range rows {
			ociUID := strField(rec, "oci_repo_uid")
			repoID := strField(rec, "repo_id")
			if ociUID != "" && repoID != "" {
				snapshot.GitOpsECRBridges[ociUID] = append(snapshot.GitOpsECRBridges[ociUID], GitOpsImageBridge{
					OCIRepoUID:   ociUID,
					AppUID:       strField(rec, "app_uid"),
					RepositoryID: repoID,
				})
				candidateRepos[repoID] = struct{}{}
			}
		}
	}

	for _, batch := range chunkStrings(resourceUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupWorkloadUsesCypher, map[string]any{
			"resource_uids": batch,
			"limit":         rowLimit,
		})
		if err != nil {
			return nil, fmt.Errorf("lookup workload uses bridges: %w", err)
		}
		for _, rec := range rows {
			uid := strField(rec, "resource_uid")
			repoID := strField(rec, "repo_id")
			if uid != "" && repoID != "" {
				snapshot.WorkloadUsesByResourceUID[uid] = append(snapshot.WorkloadUsesByResourceUID[uid], repoID)
				candidateRepos[repoID] = struct{}{}
			}
		}
	}
	for k, v := range snapshot.WorkloadUsesByResourceUID {
		snapshot.WorkloadUsesByResourceUID[k] = uniqueSortedStrings(v)
	}

	return sortedMapKeys(candidateRepos), nil
}

func (r Neo4jEvidenceReader) loadGitOpsRepoProfiles(
	ctx context.Context,
	repoIDs []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(repoIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupGitOpsRepoProfilesCypher, map[string]any{
			"repo_ids": batch,
			"limit":    rowLimit,
		})
		if err != nil {
			return fmt.Errorf("lookup gitops shared control repo profiles: %w", err)
		}
		for _, rec := range rows {
			repoID := strField(rec, "repo_id")
			if repoID == "" {
				continue
			}
			profile, exists := snapshot.GitOpsRepoProfiles[repoID]
			if !exists {
				profile = GitOpsRepoProfile{
					RepositoryID:     repoID,
					AppUIDs:          make(map[string]struct{}),
					PrivateECRKeys:   make(map[string]struct{}),
					BuiltFromRepoIDs: make(map[string]struct{}),
				}
			}
			if appUID := strField(rec, "app_uid"); appUID != "" {
				profile.AppUIDs[appUID] = struct{}{}
			}
			if imgRepoID := strField(rec, "image_repository_id"); imgRepoID != "" {
				parsed := ParseImageRef(imgRepoID)
				if parsed.IsPrivateECR && !parsed.IsBareLibrary && !IsThirdPartyHost(parsed.RegistryHost) {
					if key := parsed.CanonicalRepoKey(); key != "" {
						profile.PrivateECRKeys[key] = struct{}{}
					}
				}
			}
			if bfRepo := strField(rec, "built_from_repo_id"); bfRepo != "" {
				profile.BuiltFromRepoIDs[bfRepo] = struct{}{}
			}
			snapshot.GitOpsRepoProfiles[repoID] = profile
		}
	}
	return nil
}

func chunkStrings(values []string, size int) [][]string {
	if len(values) == 0 {
		return nil
	}
	if size <= 0 {
		size = defaultGraphBatchSize
	}
	chunks := make([][]string, 0, (len(values)+size-1)/size)
	for start := 0; start < len(values); start += size {
		end := min(start+size, len(values))
		chunks = append(chunks, values[start:end])
	}
	return chunks
}

func strField(rec map[string]any, key string) string {
	v, _ := rec[key].(string)
	return strings.TrimSpace(v)
}
