// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// remoteStateClosureReaders returns the repositories whose
// terraform_remote_state evidence touches an owed repository (issue #12701):
// an owed reader's own linked reads (forward) and any reader of a state key
// an owed repository owns (reverse). Evidence lives under the reader's
// generation, so these readers are affected exactly as inbound sources are.
// A read that links to no single owner writes nothing and adds no reader.
func remoteStateClosureReaders(
	index relationships.TerraformRemoteStateIndex,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) map[string]struct{} {
	readers := map[string]struct{}{}
	for _, fact := range relationships.ResolveTerraformRemoteStateEvidence(index, repoIDSet(owedRepos)).Evidence {
		readers[fact.SourceRepoID] = struct{}{}
	}
	return readers
}

// remoteStateAffectedEvidence returns the remote-state evidence of every
// affected reader, which is what the whole pass writes for those partitions,
// and the owed-relative tallies the pass reports: forward for owed readers,
// reverse for readers pulled in by an owed key owner.
func remoteStateAffectedEvidence(
	index relationships.TerraformRemoteStateIndex,
	affectedRepos map[string]backfill.RepositoryGenerationIdentity,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) ([]relationships.EvidenceFact, relationships.TerraformRemoteStateResolution) {
	affected := repoIDSet(affectedRepos)
	var evidence []relationships.EvidenceFact
	for _, fact := range relationships.ResolveTerraformRemoteStateEvidence(index, affected).Evidence {
		if _, ok := affected[fact.SourceRepoID]; ok {
			evidence = append(evidence, fact)
		}
	}
	return evidence, relationships.ResolveTerraformRemoteStateEvidence(index, repoIDSet(owedRepos))
}

// repoIDSet returns the repository ids of repos.
func repoIDSet(repos map[string]backfill.RepositoryGenerationIdentity) map[string]struct{} {
	out := make(map[string]struct{}, len(repos))
	for repoID := range repos {
		out[repoID] = struct{}{}
	}
	return out
}
