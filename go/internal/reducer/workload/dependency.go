// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import workloadid "github.com/eshu-hq/eshu/go/internal/contract/workload/id"

// RepoDependencyRow is one canonical repository DEPENDS_ON edge payload.
type RepoDependencyRow struct {
	DependencyName string
	RepoID         string
	TargetRepoID   string
	Reason         string
}

// WorkloadDependencyRow is one canonical workload DEPENDS_ON edge payload.
type WorkloadDependencyRow struct {
	DependencyName   string
	RepoID           string
	TargetRepoID     string
	TargetWorkloadID string
	WorkloadID       string
}

// BuildRepoDependencyRows builds deduplicated repository dependency edge rows
// from repo descriptors, a per-repo dependency name list, and a name-to-ID map
// for target repositories.
func BuildRepoDependencyRows(
	descriptors []RepoDescriptor,
	dependenciesByRepo map[string][]string,
	targetRepoIDs map[string]string,
) []RepoDependencyRow {
	seen := make(map[string]struct{})
	var rows []RepoDependencyRow

	for _, descriptor := range descriptors {
		deps := dependenciesByRepo[descriptor.RepoID]
		for _, depName := range deps {
			targetRepoID := targetRepoIDs[depName]
			if targetRepoID == "" {
				continue
			}
			edgeKey := descriptor.RepoID + "|" + targetRepoID
			if _, ok := seen[edgeKey]; ok {
				continue
			}
			seen[edgeKey] = struct{}{}
			rows = append(rows, RepoDependencyRow{
				DependencyName: depName,
				RepoID:         descriptor.RepoID,
				TargetRepoID:   targetRepoID,
				Reason:         "Runtime services list declares dependency on " + depName,
			})
		}
	}

	return rows
}

// BuildWorkloadDependencyRows builds deduplicated workload dependency edge rows
// from repo descriptors, a per-repo dependency name list, and a name-to-ID map
// for target repositories.
func BuildWorkloadDependencyRows(
	descriptors []RepoDescriptor,
	dependenciesByRepo map[string][]string,
	targetRepoIDs map[string]string,
	tally *workloadid.RejectionTally,
) []WorkloadDependencyRow {
	seen := make(map[string]struct{})
	var rows []WorkloadDependencyRow

	for _, descriptor := range descriptors {
		deps := dependenciesByRepo[descriptor.RepoID]
		for _, depName := range deps {
			targetRepoID := targetRepoIDs[depName]
			if targetRepoID == "" {
				continue
			}
			targetWorkloadID := workloadid.NewWorkloadID(targetRepoID, depName).String()
			if targetWorkloadID == "" {
				// A blank depName or a colon-bearing one yields the empty
				// id; emitting it would key a shared edge row, so the row
				// is dropped (#6580 P1) and the drop is counted (#5385).
				tally.Note(workloadid.ClassifyWorkloadRejection(targetRepoID, depName))
				continue
			}
			edgeKey := descriptor.WorkloadID + "|" + targetRepoID
			if _, ok := seen[edgeKey]; ok {
				continue
			}
			seen[edgeKey] = struct{}{}
			rows = append(rows, WorkloadDependencyRow{
				DependencyName:   depName,
				RepoID:           descriptor.RepoID,
				TargetRepoID:     targetRepoID,
				TargetWorkloadID: targetWorkloadID,
				WorkloadID:       descriptor.WorkloadID,
			})
		}
	}

	return rows
}
