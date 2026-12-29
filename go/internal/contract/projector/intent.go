// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"fmt"

	contentcontract "github.com/eshu-hq/eshu/go/internal/contract/content"
)

// ReducerIntent describes one shared-domain work item emitted after
// source-local projection, parameterized over the domain string type D.
type ReducerIntent[D ~string] struct {
	ScopeID      string
	GenerationID string
	Domain       D
	EntityKey    string
	Reason       string
	FactID       string
	SourceSystem string
	Payload      map[string]any
}

// ScopeGenerationKey returns the stable scope-generation identity for the
// intent.
func (i ReducerIntent[D]) ScopeGenerationKey() string {
	return fmt.Sprintf("%s:%s", i.ScopeID, i.GenerationID)
}

// IntentResult reports the outcome of one Enqueue call.
type IntentResult struct {
	Count int
}

// ReducerIntentWriter admits reducer intents into the queue.
type ReducerIntentWriter[D ~string] interface {
	Enqueue(context.Context, []ReducerIntent[D]) (IntentResult, error)
}

// Result is what one projection reports back to the service loop.
type Result struct {
	ScopeID      string
	GenerationID string
	Content      contentcontract.Result
	Intents      IntentResult
}

// ScopeGenerationKey returns the stable scope-generation identity for the
// result.
func (r Result) ScopeGenerationKey() string {
	return fmt.Sprintf("%s:%s", r.ScopeID, r.GenerationID)
}
