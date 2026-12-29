// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"

// Failure classes aliasing the Layer 0 AWS carry-forward definitions.
const (
	FailureClassSourceRead    = carrycontract.FailureClassSourceRead
	FailureClassSourceChanged = carrycontract.FailureClassSourceChanged
	FailureClassGrantRead     = carrycontract.FailureClassGrantRead
)

// ErrSourceChanged aliases the Layer 0 carry source-changed sentinel.
var ErrSourceChanged = carrycontract.ErrSourceChanged

// SourceChangedError aliases the Layer 0 typed source-changed error.
type SourceChangedError = carrycontract.SourceChangedError

// SourceReadError aliases the Layer 0 typed source-read error.
type SourceReadError = carrycontract.SourceReadError

// GrantReadError aliases the Layer 0 typed grant-read error.
type GrantReadError = carrycontract.GrantReadError
