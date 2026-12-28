// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"strings"

	gcpfreshness "github.com/eshu-hq/eshu/go/internal/contract/freshness/gcp"
)

// EventKind aliases the Layer 0 contract definition.
type EventKind = gcpfreshness.EventKind

// TriggerStatus aliases the Layer 0 contract definition.
type TriggerStatus = gcpfreshness.TriggerStatus

// DeltaAction aliases the Layer 0 contract definition.
type DeltaAction = gcpfreshness.DeltaAction

// ReconciliationMode aliases the Layer 0 contract definition.
type ReconciliationMode = gcpfreshness.ReconciliationMode

// Trigger aliases the Layer 0 contract definition.
type Trigger = gcpfreshness.Trigger

// StoredTrigger aliases the Layer 0 contract definition.
type StoredTrigger = gcpfreshness.StoredTrigger

// Target aliases the Layer 0 contract definition.
type Target = gcpfreshness.Target

// Constants aliasing the Layer 0 contract definitions.
const (
	EventKindAssetChange            = gcpfreshness.EventKindAssetChange
	EventKindAssetDeleted           = gcpfreshness.EventKindAssetDeleted
	TriggerStatusQueued             = gcpfreshness.TriggerStatusQueued
	TriggerStatusClaimed            = gcpfreshness.TriggerStatusClaimed
	TriggerStatusHandedOff          = gcpfreshness.TriggerStatusHandedOff
	TriggerStatusFailed             = gcpfreshness.TriggerStatusFailed
	MaxAssetNameBytes               = gcpfreshness.MaxAssetNameBytes
	MaxChangeMarkerBytes            = gcpfreshness.MaxChangeMarkerBytes
	DeltaActionUpsert               = gcpfreshness.DeltaActionUpsert
	DeltaActionDelete               = gcpfreshness.DeltaActionDelete
	DeltaActionUnknown              = gcpfreshness.DeltaActionUnknown
	ReconciliationModeResourceDelta = gcpfreshness.ReconciliationModeResourceDelta
	ReconciliationModeFullBackstop  = gcpfreshness.ReconciliationModeFullBackstop
)

// NewStoredTrigger aliases the Layer 0 contract constructor.
var NewStoredTrigger = gcpfreshness.NewStoredTrigger

func containsDisallowedControlByte(value string) bool {
	return strings.ContainsAny(value, "\x00\r\n")
}
