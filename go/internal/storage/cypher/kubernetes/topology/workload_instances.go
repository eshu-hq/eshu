// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"fmt"
	"strings"

	reducertopology "github.com/eshu-hq/eshu/go/internal/contract/model/kube"
)

// WorkloadInstanceGraphReader runs one read-only Cypher statement and returns its rows.
type WorkloadInstanceGraphReader interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// workloadInstancesByRepoIDCypher seeks WorkloadInstance on the
// workload_instance_repo_id index.
const workloadInstancesByRepoIDCypher = `UNWIND $rows AS row
MATCH (wi:WorkloadInstance {repo_id: row.repo_id})
RETURN row.repo_id AS matched_repo_id, wi.id AS instance_id,
       wi.name AS instance_name, wi.environment AS instance_environment`

// workloadInstancesByDeploymentSourceCypher seeks the Repository by its
// unique id, then walks inbound DEPLOYMENT_SOURCE edges.
const workloadInstancesByDeploymentSourceCypher = `UNWIND $rows AS row
MATCH (repo:Repository {id: row.repo_id})<-[:DEPLOYMENT_SOURCE]-(wi:WorkloadInstance)
RETURN row.repo_id AS matched_repo_id, wi.id AS instance_id,
       wi.name AS instance_name, wi.environment AS instance_environment`

// workloadInstancesByEnvironmentAndNameCypher seeks WorkloadInstance on the
// workload_instance_environment index and filters to the observed workload
// names, allowing synced workloads whose declaring repo is not linked via
// DEPLOYMENT_SOURCE to bind when a unique exact-name instance exists in the
// matching environment.
const workloadInstancesByEnvironmentAndNameCypher = `UNWIND $rows AS row
MATCH (wi:WorkloadInstance {environment: row.environment})
WHERE wi.name IN $workload_names
RETURN wi.repo_id AS matched_repo_id, wi.id AS instance_id,
       wi.name AS instance_name, wi.environment AS instance_environment`

// WorkloadInstanceReader reads declared WorkloadInstance candidates for GitOps
// source repositories and environment-indexed fallback lookups through
// index-anchored reads merged in Go. It implements the reducer topology
// domain's WorkloadInstanceLookup.
type WorkloadInstanceReader struct {
	reader WorkloadInstanceGraphReader
}

// NewWorkloadInstanceReader returns a reader over reader.
func NewWorkloadInstanceReader(reader WorkloadInstanceGraphReader) *WorkloadInstanceReader {
	return &WorkloadInstanceReader{reader: reader}
}

// LookupWorkloadInstances returns every WorkloadInstance whose repo_id is one
// of repoIDs, followed by every WorkloadInstance whose DEPLOYMENT_SOURCE is one
// of repoIDs, and (when both environments and names are non-empty) every
// WorkloadInstance whose environment is in environments (lowercased) and whose
// exact name is in names. Duplicates across reads are kept; the caller dedupes
// on InstanceID with repo_id precedence.
func (r *WorkloadInstanceReader) LookupWorkloadInstances(ctx context.Context, repoIDs, environments, names []string) ([]reducertopology.WorkloadInstanceCandidate, error) {
	ids := uniqueSorted(repoIDs)
	lowered := make([]string, 0, len(environments))
	for _, env := range environments {
		if trimmed := strings.ToLower(strings.TrimSpace(env)); trimmed != "" {
			lowered = append(lowered, trimmed)
		}
	}
	envs := uniqueSorted(lowered)
	cleanNames := uniqueSorted(names)
	queryByEnv := len(envs) > 0 && len(cleanNames) > 0
	if len(ids) == 0 && !queryByEnv {
		return nil, nil
	}
	if r == nil || r.reader == nil {
		return nil, fmt.Errorf("kubernetes topology workload instance reader is required")
	}
	var out []reducertopology.WorkloadInstanceCandidate
	if len(ids) > 0 {
		rows := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			rows = append(rows, map[string]any{"repo_id": id})
		}
		for _, read := range []struct {
			cypher string
			via    reducertopology.WorkloadInstanceVia
		}{
			{workloadInstancesByRepoIDCypher, reducertopology.WorkloadInstanceViaRepoID},
			{workloadInstancesByDeploymentSourceCypher, reducertopology.WorkloadInstanceViaDeploymentSource},
		} {
			results, err := r.reader.Run(ctx, read.cypher, map[string]any{"rows": rows})
			if err != nil {
				return nil, fmt.Errorf("read workload instances via %s: %w", read.via, err)
			}
			for _, result := range results {
				instanceID := workloadInstanceField(result["instance_id"])
				if instanceID == "" {
					continue
				}
				out = append(out, reducertopology.WorkloadInstanceCandidate{
					RepoID:      workloadInstanceField(result["matched_repo_id"]),
					InstanceID:  instanceID,
					Name:        workloadInstanceField(result["instance_name"]),
					Environment: workloadInstanceField(result["instance_environment"]),
					Via:         read.via,
				})
			}
		}
	}
	if queryByEnv {
		rows := make([]map[string]any, 0, len(envs))
		for _, env := range envs {
			rows = append(rows, map[string]any{"environment": env})
		}
		results, err := r.reader.Run(ctx, workloadInstancesByEnvironmentAndNameCypher, map[string]any{
			"rows":           rows,
			"workload_names": cleanNames,
		})
		if err != nil {
			return nil, fmt.Errorf("read workload instances by environment: %w", err)
		}
		for _, result := range results {
			instanceID := workloadInstanceField(result["instance_id"])
			if instanceID == "" {
				continue
			}
			out = append(out, reducertopology.WorkloadInstanceCandidate{
				RepoID:      workloadInstanceField(result["matched_repo_id"]),
				InstanceID:  instanceID,
				Name:        workloadInstanceField(result["instance_name"]),
				Environment: workloadInstanceField(result["instance_environment"]),
				Via:         reducertopology.WorkloadInstanceViaEnvironmentName,
			})
		}
	}
	return out, nil
}

func workloadInstanceField(value any) string {
	text, _ := value.(string)
	return text
}
