// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"

// SourceQuery aliases the Layer 0 AWS carry source query.
type SourceQuery = carrycontract.SourceQuery

// StoredFact aliases the Layer 0 stored fact DTO.
type StoredFact = carrycontract.StoredFact

// Source aliases the Layer 0 carry source response.
type Source = carrycontract.Source

// Marker aliases the Layer 0 carried slice marker.
type Marker = carrycontract.Marker

// Verification aliases the Layer 0 carry source verification payload.
type Verification = carrycontract.Verification

// Store aliases the Layer 0 AWS carry-forward storage port.
type Store = carrycontract.Store
