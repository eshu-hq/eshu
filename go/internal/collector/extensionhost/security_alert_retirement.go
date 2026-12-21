// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"log/slog"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/security/alerts/unread"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func isSecurityAlertRetirement(item workflow.WorkItem) bool {
	return item.CollectorKind == scope.CollectorSecurityAlert &&
		shard.IsRetirement(item.ScopeID, item.AcceptanceUnitID)
}

// fulfillSecurityAlertRetirement answers a security-alert retirement work item
// (#9071) directly on the host without building a satellite request, minting a
// provider token, or launching a satellite subprocess. A deleted, renamed, or
// re-scoped target is no longer present in the satellite's target config, so
// host-side fulfillment guarantees retirement completes with zero provider calls.
//
// It returns an empty TrustedDeletion=true generation carrying
// shard.RetirementFreshnessHint and a zero-repository TargetReadState writer.
// Replaying an already-retired scope matches shard.RetirementFreshnessHint in
// the ingestion store and is skipped idempotently as unchanged.
func (s *Source) fulfillSecurityAlertRetirement(
	ctx context.Context,
	item workflow.WorkItem,
	now time.Time,
) (collector.CollectedGeneration, bool, sdkcollector.Result, ResultOrigin, error) {
	scopeID := strings.TrimSpace(item.ScopeID)
	parentScopeID := ""
	if parsed, _, ok := shard.ParseScopeID(scopeID); ok {
		parentScopeID = parsed
	}
	scopeValue := scope.IngestionScope{
		ScopeID:       scopeID,
		ParentScopeID: parentScopeID,
		SourceSystem:  item.SourceSystem,
		ScopeKind:     effectiveExtensionScopeKind(s.scopeKind, item.CollectorKind, scopeID),
		CollectorKind: item.CollectorKind,
		PartitionKey:  partitionKey(item),
		Metadata: map[string]string{
			"component_id": s.manifest.Metadata.ID,
			"instance_id":  s.collectorInstanceID,
		},
	}
	generation := scope.ScopeGeneration{
		GenerationID:           item.GenerationID,
		ScopeID:                scopeID,
		ObservedAt:             now,
		IngestedAt:             now,
		Status:                 scope.GenerationStatusPending,
		TriggerKind:            scope.TriggerKindSnapshot,
		FreshnessHint:          shard.RetirementFreshnessHint,
		TrustedDeletion:        true,
		SecurityAlertTargetSet: scope.NewSecurityAlertTargetSet(nil),
	}
	collected := collector.FactsFromSlice(scopeValue, generation, nil)
	collected.StateWriter = unread.Writer(unread.TargetReadState{
		GenerationID:      item.GenerationID,
		ScopeID:           scopeID,
		RepositoriesTotal: 0,
		ObservedAt:        now,
	})
	result := sdkcollector.Result{
		ProtocolVersion: s.contract.ProtocolVersion,
		State:           sdkcollector.ResultComplete,
		Generation: sdkcollector.Generation{
			ID:              item.GenerationID,
			ObservedAt:      now,
			FreshnessHint:   shard.RetirementFreshnessHint,
			TrustedDeletion: true,
		},
	}
	slog.InfoContext(ctx, "security_alert.scope_retired",
		slog.String("collector_instance_id", s.collectorInstanceID),
		slog.String("scope_id", scopeID),
		slog.String("parent_scope_id", parentScopeID),
		slog.String("generation_id", item.GenerationID),
		slog.String("freshness_hint", shard.RetirementFreshnessHint),
	)
	return collected, true, result, ResultOriginHost, nil
}
