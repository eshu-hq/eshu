// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"time"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

const generationDeadLetterReplayCompletionTimeout = 10 * time.Second

// GenerationDeadLetterSink aliases the Layer 0 generation dead-letter sink port.
type GenerationDeadLetterSink = collectorcontract.GenerationDeadLetterSink

// GenerationDeadLetterReplayCompleter aliases the Layer 0 replay completer port.
type GenerationDeadLetterReplayCompleter = collectorcontract.GenerationDeadLetterReplayCompleter

// GenerationDeadLetter aliases the Layer 0 generation dead-letter record.
type GenerationDeadLetter = collectorcontract.GenerationDeadLetter

// GenerationDeadLetterReplayCompletion aliases the Layer 0 replay completion record.
type GenerationDeadLetterReplayCompletion = collectorcontract.GenerationDeadLetterReplayCompletion

// GenerationDeadLetterReplayFilter aliases the Layer 0 replay filter.
type GenerationDeadLetterReplayFilter = collectorcontract.GenerationDeadLetterReplayFilter

// GenerationDeadLetterReplayResult aliases the Layer 0 replay result.
type GenerationDeadLetterReplayResult = collectorcontract.GenerationDeadLetterReplayResult

func generationDeadLetterPayloadReference(
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
) map[string]string {
	ref := map[string]string{
		"collector_kind": string(scopeValue.CollectorKind),
		"generation_id":  generation.GenerationID,
		"partition_key":  scopeValue.PartitionKey,
		"scope_id":       scopeValue.ScopeID,
		"scope_kind":     string(scopeValue.ScopeKind),
		"source_system":  scopeValue.SourceSystem,
		"trigger_kind":   string(generation.TriggerKind),
	}
	if generation.FreshnessHint != "" {
		ref["freshness_hint"] = generation.FreshnessHint
	}
	return ref
}
