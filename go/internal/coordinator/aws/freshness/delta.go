// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// MaxCoalescedResourceDeltas is the maximum number of distinct AWS resources
// retained in one ResourceDeltaBatch before falling back to a full slice scan.
const MaxCoalescedResourceDeltas = 64

// ResourceDeltaHint is one deduplicated resource-level change hint within a
// single AWS freshness slice. Raw AWS Config configuration bodies are never
// retained.
type ResourceDeltaHint struct {
	ResourceType string
	ResourceID   string
	ResourceARN  string
	Action       DeltaAction
	ChangeMarker string
	ObservedAt   time.Time
}

// ResourceDeltaBatch is the bounded coalesced delta plan for one AWS
// FreshnessKey. When RequiresFullSliceScan is true, Mode is
// ReconciliationModeFullBackstop and Hints is nil so collectors never apply a
// truncated or ambiguous partial delta.
type ResourceDeltaBatch struct {
	Target                Target
	FreshnessKey          string
	Mode                  ReconciliationMode
	RequiresFullSliceScan bool
	FullScanReason        string
	Hints                 []ResourceDeltaHint
	TriggerCount          int
	LatestObservedAt      time.Time
}

type resourceHintKey struct {
	resourceType string
	resourceID   string
}

type resourceTimeKey struct {
	resourceType string
	resourceID   string
	observedAt   time.Time
}

// CoalesceResourceDeltas coalesces triggers targeting a single AWS
// FreshnessKey into a bounded ResourceDeltaBatch.
//
// It returns an error when triggers is empty, any trigger fails validation, or
// triggers span more than one FreshnessKey. Otherwise it fails safe to
// RequiresFullSliceScan=true (with Mode=ReconciliationModeFullBackstop and
// Hints=nil) when any trigger lacks ResourceID, carries DeltaActionUnknown or
// an empty action, introduces conflicting upsert/delete actions for the same
// resource at an identical ObservedAt, or exceeds MaxCoalescedResourceDeltas
// distinct resources.
func CoalesceResourceDeltas(triggers []Trigger) (ResourceDeltaBatch, error) {
	if len(triggers) == 0 {
		return ResourceDeltaBatch{}, fmt.Errorf("aws freshness: at least one trigger is required to coalesce resource deltas")
	}

	normalized := make([]Trigger, len(triggers))
	var (
		target           Target
		freshnessKey     string
		latestObservedAt time.Time
	)
	for i, raw := range triggers {
		t := raw.normalized()
		if err := t.Validate(); err != nil {
			return ResourceDeltaBatch{}, fmt.Errorf("aws freshness trigger[%d]: %w", i, err)
		}
		tTarget := t.Target()
		tKey := tTarget.FreshnessKey()
		if i == 0 {
			target = tTarget
			freshnessKey = tKey
		} else if tKey != freshnessKey {
			return ResourceDeltaBatch{}, fmt.Errorf("aws freshness: mixed freshness keys %q and %q", freshnessKey, tKey)
		}
		if t.ObservedAt.After(latestObservedAt) {
			latestObservedAt = t.ObservedAt
		}
		normalized[i] = t
	}

	fullScan := func(reason string) ResourceDeltaBatch {
		return ResourceDeltaBatch{
			Target:                target,
			FreshnessKey:          freshnessKey,
			Mode:                  ReconciliationModeFullBackstop,
			RequiresFullSliceScan: true,
			FullScanReason:        reason,
			Hints:                 nil,
			TriggerCount:          len(normalized),
			LatestObservedAt:      latestObservedAt,
		}
	}

	byResource := make(map[resourceHintKey]ResourceDeltaHint, min(len(normalized), MaxCoalescedResourceDeltas))
	seenAtTime := make(map[resourceTimeKey]DeltaAction, len(normalized))

	for _, t := range normalized {
		if t.ResourceID == "" {
			return fullScan("missing_resource_id"), nil
		}
		if t.DeltaAction != DeltaActionUpsert && t.DeltaAction != DeltaActionDelete {
			return fullScan("unknown_delta_action"), nil
		}

		timeKey := resourceTimeKey{
			resourceType: t.ResourceType,
			resourceID:   t.ResourceID,
			observedAt:   t.ObservedAt.UTC().Round(0),
		}
		if prevAction, ok := seenAtTime[timeKey]; ok && prevAction != t.DeltaAction {
			return fullScan("conflicting_action_same_timestamp"), nil
		}
		seenAtTime[timeKey] = t.DeltaAction

		key := resourceHintKey{
			resourceType: t.ResourceType,
			resourceID:   t.ResourceID,
		}
		candidate := ResourceDeltaHint{
			ResourceType: t.ResourceType,
			ResourceID:   t.ResourceID,
			ResourceARN:  t.ResourceARN,
			Action:       t.DeltaAction,
			ChangeMarker: t.ChangeMarker,
			ObservedAt:   t.ObservedAt,
		}
		existing, exists := byResource[key]
		if !exists {
			if len(byResource) >= MaxCoalescedResourceDeltas {
				return fullScan("delta_hint_limit_exceeded"), nil
			}
			byResource[key] = candidate
			continue
		}
		if candidate.ObservedAt.After(existing.ObservedAt) {
			byResource[key] = candidate
			continue
		}
		if candidate.ObservedAt.Equal(existing.ObservedAt) {
			if existing.ResourceARN == "" && candidate.ResourceARN != "" {
				existing.ResourceARN = candidate.ResourceARN
			}
			if candidate.ChangeMarker > existing.ChangeMarker {
				existing.ChangeMarker = candidate.ChangeMarker
			}
			byResource[key] = existing
		}
	}

	hints := make([]ResourceDeltaHint, 0, len(byResource))
	for _, hint := range byResource {
		hints = append(hints, hint)
	}
	slices.SortFunc(hints, func(a, b ResourceDeltaHint) int {
		if c := cmp.Compare(a.ResourceType, b.ResourceType); c != 0 {
			return c
		}
		return cmp.Compare(a.ResourceID, b.ResourceID)
	})

	return ResourceDeltaBatch{
		Target:                target,
		FreshnessKey:          freshnessKey,
		Mode:                  ReconciliationModeResourceDelta,
		RequiresFullSliceScan: false,
		Hints:                 hints,
		TriggerCount:          len(normalized),
		LatestObservedAt:      latestObservedAt,
	}, nil
}
