// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"strings"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// SourceSystem returns the bounded source label used to anchor a reducer
// intent. Explicit source-ref identity wins; collector kind is the fallback.
func SourceSystem(envelope facts.Envelope) string {
	if value := strings.TrimSpace(envelope.SourceRef.SourceSystem); value != "" {
		return value
	}
	return strings.TrimSpace(envelope.CollectorKind)
}

// ReducerIntent aliases the Layer 0 parameterized reducer intent contract.
type ReducerIntent = projectorcontract.ReducerIntent[reducercontract.Domain]
