// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"

// EdgeWriter aliases the Layer 0 contract.
type EdgeWriter = contractintent.EdgeWriter

// PartitionLeaseManager aliases the Layer 0 contract.
type PartitionLeaseManager = contractintent.PartitionLeaseManager

// AcceptedGenerationLookup aliases the Layer 0 contract.
type AcceptedGenerationLookup = contractintent.AcceptedGenerationLookup

// AcceptedGenerationPrefetch aliases the Layer 0 contract.
type AcceptedGenerationPrefetch = contractintent.AcceptedGenerationPrefetch

const (
	UnroutableReasonMissingRequiredField = contractintent.UnroutableReasonMissingRequiredField
	UnroutableReasonNoStatementForType   = contractintent.UnroutableReasonNoStatementForType
)

// UnroutableRow aliases the Layer 0 contract.
type UnroutableRow = contractintent.UnroutableRow

// WriteReport aliases the Layer 0 contract.
type WriteReport = contractintent.WriteReport
