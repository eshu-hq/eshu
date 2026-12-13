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

// remoteStateReaderPartitions returns, per closure reader, the (scope_id,
// generation_id) partitions its reads were observed in when the index was
// loaded. The closure loads those partitions rather than whatever the reader's
// active generation is by the time the affected set is read: if the reader
// advanced in between, the snapshot then sees two generations of one scope and
// skips it, instead of filing the observed generation's read under the new one
// (#12701). A read with no observed partition (a synthetic read) is omitted,
// and the closure falls back to the reader's affected partition.
func remoteStateReaderPartitions(
	index relationships.TerraformRemoteStateIndex,
	readers map[string]struct{},
) map[string]map[backfill.ScopeGenerationPartition]struct{} {
	out := map[string]map[backfill.ScopeGenerationPartition]struct{}{}
	for _, read := range index.Reads {
		if _, ok := readers[read.ReaderRepoID]; !ok || read.ReaderScopeID == "" || read.ReaderGenerationID == "" {
			continue
		}
		if out[read.ReaderRepoID] == nil {
			out[read.ReaderRepoID] = map[backfill.ScopeGenerationPartition]struct{}{}
		}
		out[read.ReaderRepoID][backfill.ScopeGenerationPartition{
			ScopeID: read.ReaderScopeID, GenerationID: read.ReaderGenerationID,
		}] = struct{}{}
	}
	return out
}

// withoutStaleRemoteStateReads returns index without the reads of an affected
// reader that were observed in a different partition than the one the pass
// writes under. Evidence belongs to the generation that declared the read: a
// reader that advanced after the index load may have dropped it, so emitting it
// under the new generation would file evidence the whole pass never would. A
// read with no observed scope or generation, or of a reader outside affected,
// is kept.
func withoutStaleRemoteStateReads(
	index relationships.TerraformRemoteStateIndex,
	affected map[string]backfill.RepositoryGenerationIdentity,
) relationships.TerraformRemoteStateIndex {
	kept := make([]relationships.TerraformRemoteStateRead, 0, len(index.Reads))
	for _, read := range index.Reads {
		if identity, ok := affected[read.ReaderRepoID]; ok &&
			((read.ReaderScopeID != "" && read.ReaderScopeID != identity.ScopeID) ||
				(read.ReaderGenerationID != "" && read.ReaderGenerationID != identity.GenerationID)) {
			continue
		}
		kept = append(kept, read)
	}
	index.Reads = kept
	return index
}

// remoteStateAffectedEvidence returns the remote-state evidence of every
// affected reader, which is what the whole pass writes for those partitions,
// and the owed-relative tallies the pass reports: forward for owed readers,
// reverse for readers pulled in by an owed key owner. Reads observed in a
// partition other than their reader's affected one are refused.
func remoteStateAffectedEvidence(
	index relationships.TerraformRemoteStateIndex,
	affectedRepos map[string]backfill.RepositoryGenerationIdentity,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) ([]relationships.EvidenceFact, relationships.TerraformRemoteStateResolution) {
	index = withoutStaleRemoteStateReads(index, affectedRepos)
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
