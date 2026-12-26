// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package freshness defines the normalized AWS event-driven refresh trigger
// and bounded resource-delta coalescing contract.
//
// A freshness trigger is only a wake-up signal. It never marks AWS inventory
// truth fresh by itself; it coalesces provider events into the existing AWS
// collector claim shape so a normal metadata scan or bounded per-resource
// delta pass can refresh the affected account, region, and service tuple.
// CoalesceResourceDeltas caps distinct hints at MaxCoalescedResourceDeltas
// (64) per FreshnessKey and fails safe to ReconciliationModeFullBackstop with
// RequiresFullSliceScan=true and Hints=nil on missing resource identity,
// unknown or empty actions, same-timestamp action conflicts, or overflow.
// Baseline scheduled scans remain authoritative and should continue to run
// even when this layer is enabled.
//
// Raw AWS Config configuration bodies are never retained on Trigger or
// ResourceDeltaHint. The package is host-owned scheduling state (coordinator
// area): the trigger store, the freshness and scheduled planners, and webhook
// intake import it, and it resolves to no collector or satellite code (see
// TestProductionFilesHaveNoCollectorImports), so the coordinator keeps
// scheduling AWS work after the in-tree collector tree is deleted. The
// service-kind vocabulary in servicekinds.go is the schedulable set, pinned
// to the scanner registry until the registry leaves the tree.
package freshness
