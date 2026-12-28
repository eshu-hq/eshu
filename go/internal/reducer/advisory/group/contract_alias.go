// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import advisorycontract "github.com/eshu-hq/eshu/go/internal/contract/advisory"

// WinnerRow aliases the Layer 0 contract definition.
type WinnerRow = advisorycontract.WinnerRow

// WinnersFullSweepState aliases the Layer 0 contract definition.
type WinnersFullSweepState = advisorycontract.WinnersFullSweepState

// WinnersReader aliases the Layer 0 contract port.
type WinnersReader = advisorycontract.WinnersReader

// EntityKeyPrefix aliases the Layer 0 contract constant.
const EntityKeyPrefix = advisorycontract.EntityKeyPrefix

// Winners watermark failure classes aliasing the Layer 0 definitions.
const (
	WinnersWatermarkNotReadyFailureClass = advisorycontract.WinnersWatermarkNotReadyFailureClass
	WinnersWatermarkStaleFailureClass    = advisorycontract.WinnersWatermarkStaleFailureClass
	PayloadKeyFirstUnderlyingDataAt      = advisorycontract.PayloadKeyFirstUnderlyingDataAt
)

// EntityKey aliases the Layer 0 derivation.
var EntityKey = advisorycontract.EntityKey

// GroupIDFromEntityKey aliases the Layer 0 derivation.
var GroupIDFromEntityKey = advisorycontract.GroupIDFromEntityKey
