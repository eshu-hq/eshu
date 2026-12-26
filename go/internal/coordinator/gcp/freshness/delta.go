// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// MaxCoalescedResourceDeltas is the maximum number of distinct GCP assets
// retained in one ResourceDeltaBatch before falling back to a full slice scan.
const MaxCoalescedResourceDeltas = 64

// ResourceDeltaHint is one deduplicated asset-level change hint within a
// single GCP freshness slice. Raw resource.data and IAM policy blobs are never
// retained.
type ResourceDeltaHint struct {
	AssetType    string
	AssetName    string
	Action       DeltaAction
	ChangeMarker string
	ObservedAt   time.Time
}

// ResourceDeltaBatch is the bounded coalesced delta plan for one GCP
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

type assetHintKey struct {
	assetType string
	assetName string
}

type assetTimeKey struct {
	assetType  string
	assetName  string
	observedAt time.Time
}

// CoalesceResourceDeltas coalesces triggers targeting a single GCP
// FreshnessKey into a bounded ResourceDeltaBatch.
//
// It returns an error when triggers is empty, any trigger fails validation, or
// triggers span more than one FreshnessKey. Otherwise it fails safe to
// RequiresFullSliceScan=true (with Mode=ReconciliationModeFullBackstop and
// Hints=nil) when any trigger lacks AssetName, carries DeltaActionUnknown or
// an empty action, introduces conflicting upsert/delete actions for the same
// asset at an identical ObservedAt, or exceeds MaxCoalescedResourceDeltas
// distinct assets.
func CoalesceResourceDeltas(triggers []Trigger) (ResourceDeltaBatch, error) {
	if len(triggers) == 0 {
		return ResourceDeltaBatch{}, fmt.Errorf("gcp freshness: at least one trigger is required to coalesce resource deltas")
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
			return ResourceDeltaBatch{}, fmt.Errorf("gcp freshness trigger[%d]: %w", i, err)
		}
		tTarget := t.Target()
		tKey := tTarget.FreshnessKey()
		if i == 0 {
			target = tTarget
			freshnessKey = tKey
		} else if tKey != freshnessKey {
			return ResourceDeltaBatch{}, fmt.Errorf("gcp freshness: mixed freshness keys %q and %q", freshnessKey, tKey)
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

	byAsset := make(map[assetHintKey]ResourceDeltaHint, min(len(normalized), MaxCoalescedResourceDeltas))
	seenAtTime := make(map[assetTimeKey]DeltaAction, len(normalized))

	for _, t := range normalized {
		if t.AssetName == "" {
			return fullScan("missing_asset_name"), nil
		}
		if t.DeltaAction != DeltaActionUpsert && t.DeltaAction != DeltaActionDelete {
			return fullScan("unknown_delta_action"), nil
		}

		timeKey := assetTimeKey{
			assetType:  t.AssetType,
			assetName:  t.AssetName,
			observedAt: t.ObservedAt.UTC().Round(0),
		}
		if prevAction, ok := seenAtTime[timeKey]; ok && prevAction != t.DeltaAction {
			return fullScan("conflicting_action_same_timestamp"), nil
		}
		seenAtTime[timeKey] = t.DeltaAction

		key := assetHintKey{
			assetType: t.AssetType,
			assetName: t.AssetName,
		}
		candidate := ResourceDeltaHint{
			AssetType:    t.AssetType,
			AssetName:    t.AssetName,
			Action:       t.DeltaAction,
			ChangeMarker: t.ChangeMarker,
			ObservedAt:   t.ObservedAt,
		}
		existing, exists := byAsset[key]
		if !exists {
			if len(byAsset) >= MaxCoalescedResourceDeltas {
				return fullScan("delta_hint_limit_exceeded"), nil
			}
			byAsset[key] = candidate
			continue
		}
		if candidate.ObservedAt.After(existing.ObservedAt) {
			byAsset[key] = candidate
			continue
		}
		if candidate.ObservedAt.Equal(existing.ObservedAt) && candidate.ChangeMarker > existing.ChangeMarker {
			existing.ChangeMarker = candidate.ChangeMarker
			byAsset[key] = existing
		}
	}

	hints := make([]ResourceDeltaHint, 0, len(byAsset))
	for _, hint := range byAsset {
		hints = append(hints, hint)
	}
	slices.SortFunc(hints, func(a, b ResourceDeltaHint) int {
		if c := cmp.Compare(a.AssetType, b.AssetType); c != 0 {
			return c
		}
		return cmp.Compare(a.AssetName, b.AssetName)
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
