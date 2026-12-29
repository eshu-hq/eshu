// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted

import (
	"context"
	"fmt"
	"sort"
	"strings"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
)

// remoteStateClosureReaders returns the repositories whose
// terraform_remote_state evidence touches an owed repository (issues #12701,
// #12724): an owed reader (forward) and any reader of a state key an owed
// repository currently owns (reverse), whatever the match outcome. Evidence
// lives under the reader's generation, so these readers are affected exactly
// as inbound sources are. A read whose key an owed owner made ambiguous still
// adds its reader, so the pass re-derives that reader's evidence (zero links)
// and retracts the row it linked before. Readers whose stored evidence targets
// an owed repository that no longer owns the key come from
// loadStoredRemoteStateReaders.
func remoteStateClosureReaders(
	index tfremote.TerraformRemoteStateIndex,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) map[string]struct{} {
	readers := map[string]struct{}{}
	for _, read := range index.Reads {
		reader := strings.TrimSpace(read.ReaderRepoID)
		if reader == "" {
			continue
		}
		if _, owed := owedRepos[reader]; owed {
			readers[reader] = struct{}{}
			continue
		}
		for _, owner := range index.Owners[read.Request.Key] {
			if _, owed := owedRepos[strings.TrimSpace(owner.Row.RepoID)]; owed {
				readers[reader] = struct{}{}
				break
			}
		}
	}
	return readers
}

// listStoredRemoteStateReadersSQL returns the readers whose committed
// terraform_remote_state evidence, under a generation the index observed a
// read in, targets one of the given repositories (#12724). It is the reverse
// arm for an owner that dropped or moved a key: that owner is gone from the
// index's owner set, so only the stored row still names it. The generation and
// relationship_type equality ride relationship_evidence_generation_idx; kind
// and type are bound from the Go constants.
const listStoredRemoteStateReadersSQL = `
SELECT DISTINCT source_repo_id
FROM relationship_evidence_facts
WHERE generation_id = ANY($1::text[])
  AND relationship_type = $2
  AND evidence_kind = $3
  AND target_repo_id = ANY($4::text[])
  AND source_repo_id IS NOT NULL
ORDER BY source_repo_id
`

// loadStoredRemoteStateReaders returns the readers of index whose stored
// remote-state evidence targets an owed repository. Only generations the
// index observed a read in are searched, so a reader that no longer reads
// remote state, or a superseded generation, is never pulled in by this arm.
func loadStoredRemoteStateReaders(
	ctx context.Context,
	queryer db.Queryer,
	index tfremote.TerraformRemoteStateIndex,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) (map[string]struct{}, error) {
	readers := map[string]struct{}{}
	generations := map[string]struct{}{}
	for _, read := range index.Reads {
		if generationID := strings.TrimSpace(read.ReaderGenerationID); generationID != "" {
			generations[generationID] = struct{}{}
		}
	}
	if len(generations) == 0 || len(owedRepos) == 0 {
		return readers, nil
	}
	rows, err := queryer.QueryContext(ctx, listStoredRemoteStateReadersSQL,
		sortedRemoteStateKeys(generations),
		string(relationships.RelReadsConfigFrom),
		string(relationships.EvidenceKindTerraformRemoteState),
		sortedRemoteStateKeys(repoIDSet(owedRepos)),
	)
	if err != nil {
		return nil, fmt.Errorf("list stored terraform_remote_state readers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var repoID string
		if err := rows.Scan(&repoID); err != nil {
			return nil, fmt.Errorf("scan stored terraform_remote_state reader: %w", err)
		}
		readers[repoID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate stored terraform_remote_state readers: %w", err)
	}
	return readers, nil
}

// sortedRemoteStateKeys returns the keys of set in ascending order.
func sortedRemoteStateKeys(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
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
	index tfremote.TerraformRemoteStateIndex,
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
	index tfremote.TerraformRemoteStateIndex,
	affected map[string]backfill.RepositoryGenerationIdentity,
) tfremote.TerraformRemoteStateIndex {
	kept := make([]tfremote.TerraformRemoteStateRead, 0, len(index.Reads))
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
	index tfremote.TerraformRemoteStateIndex,
	affectedRepos map[string]backfill.RepositoryGenerationIdentity,
	owedRepos map[string]backfill.RepositoryGenerationIdentity,
) ([]relationships.EvidenceFact, tfremote.TerraformRemoteStateResolution) {
	index = withoutStaleRemoteStateReads(index, affectedRepos)
	affected := repoIDSet(affectedRepos)
	var evidence []relationships.EvidenceFact
	for _, fact := range tfremote.ResolveTerraformRemoteStateEvidence(index, affected).Evidence {
		if _, ok := affected[fact.SourceRepoID]; ok {
			evidence = append(evidence, fact)
		}
	}
	return evidence, tfremote.ResolveTerraformRemoteStateEvidence(index, repoIDSet(owedRepos))
}

// repoIDSet returns the repository ids of repos.
func repoIDSet(repos map[string]backfill.RepositoryGenerationIdentity) map[string]struct{} {
	out := make(map[string]struct{}, len(repos))
	for repoID := range repos {
		out[repoID] = struct{}{}
	}
	return out
}
