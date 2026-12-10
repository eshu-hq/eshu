// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"strings"
)

const (
	defaultGraphBatchSize     = 500
	defaultGraphRowLimit      = 10_000
	defaultGitOpsPerRepoLimit = 1_000
)

var (
	cfnECRResourceTypes    = []string{"AWS::ECR::Repository"}
	cfnLambdaResourceTypes = []string{"AWS::Lambda::Function", "AWS::Serverless::Function"}
)

// Neo4jEvidenceReader loads bounded graph evidence for derived ownership
// correlation using indexed UNWIND queries and explicit truncation flags.
type Neo4jEvidenceReader struct {
	Graph              GraphQueryRunner
	BatchSize          int
	RowLimit           int
	GitOpsPerRepoLimit int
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
		IaCByMatchName:            make(map[IaCMatchKey][]IaCDeclaration),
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
	gitOpsPerRepoLimit := r.GitOpsPerRepoLimit
	if gitOpsPerRepoLimit <= 0 {
		gitOpsPerRepoLimit = defaultGitOpsPerRepoLimit
	}

	if err := r.loadOCIRepoEvidence(ctx, req.OCIRepoUIDs, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadLambdaBuiltFrom(ctx, req.LambdaUIDs, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadIaCEvidence(ctx, req, batchSize, rowLimit, &snapshot); err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	candidateGitOpsRepos, err := r.loadGitOpsAndWorkloadBridges(ctx, req.OCIRepoUIDs, req.ResourceUIDs, batchSize, rowLimit, &snapshot)
	if err != nil {
		return GraphEvidenceSnapshot{}, err
	}
	if err := r.loadGitOpsRepoProfiles(ctx, candidateGitOpsRepos, batchSize, gitOpsPerRepoLimit, &snapshot); err != nil {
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
			"limit":         rowLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup oci repo exact built_from: %w", err)
		}
		if len(bfRows) > rowLimit {
			snapshot.Truncated.OCIRepoBuiltFrom = true
			bfRows = bfRows[:rowLimit]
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
			"limit":       rowLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup lambda image built_from: %w", err)
		}
		if len(rows) > rowLimit {
			snapshot.Truncated.LambdaBuiltFrom = true
			rows = rows[:rowLimit]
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
	req GraphEvidenceRequest,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(req.ResourceUIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupIaCStateMatchedCypher, map[string]any{
			"resource_uids": batch,
			"limit":         rowLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup state-matched terraform resources: %w", err)
		}
		if len(rows) > rowLimit {
			snapshot.Truncated.IaCStateMatched = true
			rows = rows[:rowLimit]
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

	if err := r.loadTypedIaCDeclarations(ctx, ResourceTypeECRRepository, cfnECRResourceTypes, req.ECRIaCMatchNames, batchSize, rowLimit, snapshot); err != nil {
		return err
	}
	return r.loadTypedIaCDeclarations(ctx, ResourceTypeLambdaFunction, cfnLambdaResourceTypes, req.LambdaIaCMatchNames, batchSize, rowLimit, snapshot)
}

func (r Neo4jEvidenceReader) loadTypedIaCDeclarations(
	ctx context.Context,
	resourceType string,
	cfnTypes []string,
	matchNames []string,
	batchSize int,
	rowLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	tfPrefix := resourceType + "."
	for _, batch := range chunkStrings(matchNames, batchSize) {
		tfAddresses := make([]string, 0, len(batch))
		for _, name := range batch {
			tfAddresses = append(tfAddresses, tfPrefix+name)
		}
		tfRows, err := r.Graph.Run(ctx, lookupTerraformResourceByAddressCypher, map[string]any{
			"match_addresses": tfAddresses,
			"resource_type":   resourceType,
			"limit":           rowLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup terraform resource declarations (%s): %w", resourceType, err)
		}
		if len(tfRows) > rowLimit {
			snapshot.Truncated.IaCByMatchName = true
			tfRows = tfRows[:rowLimit]
		}
		for _, rec := range tfRows {
			addr := strField(rec, "match_address")
			repoID := strField(rec, "repo_id")
			if !strings.HasPrefix(addr, tfPrefix) || repoID == "" {
				continue
			}
			name := strings.TrimPrefix(addr, tfPrefix)
			key := IaCMatchKey{ResourceType: resourceType, MatchName: name}
			snapshot.IaCByMatchName[key] = append(snapshot.IaCByMatchName[key], IaCDeclaration{
				ResourceType: resourceType,
				MatchName:    name,
				RepositoryID: repoID,
				MatchKey:     addr,
				SourceKind:   "terraform_resource",
			})
		}

		cfRows, err := r.Graph.Run(ctx, lookupCloudFormationResourceByNameCypher, map[string]any{
			"match_names":        batch,
			"cfn_resource_types": cfnTypes,
			"limit":              rowLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup cloudformation resource declarations (%s): %w", resourceType, err)
		}
		if len(cfRows) > rowLimit {
			snapshot.Truncated.IaCByMatchName = true
			cfRows = cfRows[:rowLimit]
		}
		for _, rec := range cfRows {
			name := strField(rec, "match_name")
			repoID := strField(rec, "repo_id")
			if name != "" && repoID != "" {
				key := IaCMatchKey{ResourceType: resourceType, MatchName: name}
				snapshot.IaCByMatchName[key] = append(snapshot.IaCByMatchName[key], IaCDeclaration{
					ResourceType: resourceType,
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
			"limit":         rowLimit + 1,
		})
		if err != nil {
			return nil, fmt.Errorf("lookup gitops ecr image bridges: %w", err)
		}
		if len(rows) > rowLimit {
			snapshot.Truncated.GitOpsECRBridges = true
			rows = rows[:rowLimit]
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
			"limit":         rowLimit + 1,
		})
		if err != nil {
			return nil, fmt.Errorf("lookup workload uses bridges: %w", err)
		}
		if len(rows) > rowLimit {
			snapshot.Truncated.WorkloadUses = true
			rows = rows[:rowLimit]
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
	perRepoLimit int,
	snapshot *GraphEvidenceSnapshot,
) error {
	for _, batch := range chunkStrings(repoIDs, batchSize) {
		rows, err := r.Graph.Run(ctx, lookupGitOpsRepoProfilesCypher, map[string]any{
			"repo_ids":                batch,
			"per_repo_limit":          perRepoLimit,
			"per_repo_limit_plus_one": perRepoLimit + 1,
		})
		if err != nil {
			return fmt.Errorf("lookup gitops shared control repo profiles: %w", err)
		}
		for _, rec := range rows {
			repoID := strField(rec, "repo_id")
			if repoID == "" {
				continue
			}
			profile := GitOpsRepoProfile{
				RepositoryID:     repoID,
				AppUIDs:          make(map[string]struct{}),
				PrivateECRKeys:   make(map[string]struct{}),
				BuiltFromRepoIDs: make(map[string]struct{}),
				Truncated:        boolField(rec, "truncated"),
			}
			for _, appUID := range stringSliceField(rec, "app_uids") {
				profile.AppUIDs[appUID] = struct{}{}
			}
			for _, imgRepoID := range stringSliceField(rec, "image_repository_ids") {
				parsed := ParseImageRef(imgRepoID)
				if parsed.IsPrivateECR && !parsed.IsBareLibrary && !IsThirdPartyHost(parsed.RegistryHost) {
					if key := parsed.CanonicalRepoKey(); key != "" {
						profile.PrivateECRKeys[key] = struct{}{}
					}
				}
			}
			for _, bfRepo := range stringSliceField(rec, "built_from_repo_ids") {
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

func boolField(rec map[string]any, key string) bool {
	v, _ := rec[key].(bool)
	return v
}

func stringSliceField(rec map[string]any, key string) []string {
	switch raw := rec[key].(type) {
	case []string:
		return uniqueSortedStrings(raw)
	case []any:
		out := make([]string, 0, len(raw))
		for _, elem := range raw {
			if s, ok := elem.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return uniqueSortedStrings(out)
	default:
		return nil
	}
}
