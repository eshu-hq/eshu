// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"strings"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/contract/freshness/aws"
)

// EventKind aliases the Layer 0 contract definition.
type EventKind = awsfreshness.EventKind

// TriggerStatus aliases the Layer 0 contract definition.
type TriggerStatus = awsfreshness.TriggerStatus

// DeltaAction aliases the Layer 0 contract definition.
type DeltaAction = awsfreshness.DeltaAction

// ReconciliationMode aliases the Layer 0 contract definition.
type ReconciliationMode = awsfreshness.ReconciliationMode

// Trigger aliases the Layer 0 contract definition.
type Trigger = awsfreshness.Trigger

// StoredTrigger aliases the Layer 0 contract definition.
type StoredTrigger = awsfreshness.StoredTrigger

// Target aliases the Layer 0 contract definition.
type Target = awsfreshness.Target

// Constants aliasing the Layer 0 contract definitions.
const (
	EventKindConfigChange           = awsfreshness.EventKindConfigChange
	EventKindCloudTrailAPI          = awsfreshness.EventKindCloudTrailAPI
	TriggerStatusQueued             = awsfreshness.TriggerStatusQueued
	TriggerStatusClaimed            = awsfreshness.TriggerStatusClaimed
	TriggerStatusHandedOff          = awsfreshness.TriggerStatusHandedOff
	TriggerStatusFailed             = awsfreshness.TriggerStatusFailed
	MaxResourceARNBytes             = awsfreshness.MaxResourceARNBytes
	MaxChangeMarkerBytes            = awsfreshness.MaxChangeMarkerBytes
	DeltaActionUpsert               = awsfreshness.DeltaActionUpsert
	DeltaActionDelete               = awsfreshness.DeltaActionDelete
	DeltaActionUnknown              = awsfreshness.DeltaActionUnknown
	ReconciliationModeResourceDelta = awsfreshness.ReconciliationModeResourceDelta
	ReconciliationModeFullBackstop  = awsfreshness.ReconciliationModeFullBackstop
)

// NewStoredTrigger aliases the Layer 0 contract constructor.
var NewStoredTrigger = awsfreshness.NewStoredTrigger

func containsDisallowedControlByte(value string) bool {
	return strings.ContainsAny(value, "\x00\r\n")
}
