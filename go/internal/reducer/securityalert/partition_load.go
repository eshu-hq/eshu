// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"context"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
)

// Trigger-load paths reported on the pass completion log as trigger_load.
const (
	// triggerLoadPartitionIndexed is the indexed per-partition alert read.
	triggerLoadPartitionIndexed = "partition_indexed"
	// triggerLoadGenerationKinds is the kind-filtered whole-generation read.
	triggerLoadGenerationKinds = "generation_kinds"
)

// partitionedSecurityAlertFactLoader is the optional indexed read for a
// partitioned pass that excludes unscoped alerts (#12962). It returns the
// security_alert.repository_alert facts, live and tombstoned, of one scope
// generation whose payload repository_id is in repositoryIDs, in the same
// observed_at, fact_id order as the kind-filtered generation read. It is
// declared locally for the same reason as activeRepositoryFactLoader.
type partitionedSecurityAlertFactLoader interface {
	ListSecurityAlertPartitionFacts(
		ctx context.Context,
		scopeID string,
		generationID string,
		repositoryIDs []string,
	) ([]facts.Envelope, error)
}

// sortedRepositoryIDs returns the partition's repository ids in ascending
// order, so the loader binds a deterministic array.
func (p securityAlertPartitionSpec) sortedRepositoryIDs() []string {
	ids := make([]string, 0, len(p.allowedRepositories))
	for id := range p.allowedRepositories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// loadTriggerEnvelopes loads the trigger facts of one pass, already restricted
// to the intent's partition, and names the read it used.
//
// A partitioned pass that excludes unscoped alerts admits only
// security_alert.repository_alert facts whose repository_id is in its set:
// filterEnvelopesForPartition drops every package registry fact and every
// alert of another repository. When the loader offers the indexed partition
// read, the pass reads only those alerts instead of the whole generation's
// trigger kinds, which every partition of the generation used to re-read
// (#12962). The partition filter still runs on the indexed result, so the
// read can only narrow what the pass admits, never widen it.
//
// Partition 0 (which also owns unscoped alerts and package registry facts),
// an unpartitioned intent, and a loader without the indexed read keep the
// kind-filtered generation read plus the in-memory partition filter.
func (h SecurityAlertReconciliationHandler) loadTriggerEnvelopes(
	ctx context.Context,
	intent reducercontract.Intent,
	partition securityAlertPartitionSpec,
) ([]facts.Envelope, string, error) {
	if partition.active && !partition.includeUnscopedAlerts {
		if loader, ok := h.FactLoader.(partitionedSecurityAlertFactLoader); ok {
			envelopes, err := loader.ListSecurityAlertPartitionFacts(
				ctx,
				intent.ScopeID,
				intent.GenerationID,
				partition.sortedRepositoryIDs(),
			)
			if err != nil {
				return nil, triggerLoadPartitionIndexed, factload.ClassifyFactLoadError(err)
			}
			return filterEnvelopesForPartition(envelopes, partition), triggerLoadPartitionIndexed, nil
		}
	}
	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		securityAlertReconciliationTriggerKinds(),
	)
	if err != nil {
		return nil, triggerLoadGenerationKinds, err
	}
	return filterEnvelopesForPartition(envelopes, partition), triggerLoadGenerationKinds, nil
}
