// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build ifafaultinjection

package graph

import (
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cypherretry "github.com/eshu-hq/eshu/go/internal/storage/cypher/retry"
)

// RetryingExecutorFrom unwraps an optional InstrumentedExecutor and returns
// the reducer's persistent *cypherretry.RetryingExecutor when inner is a
// reducerNeo4jExecutor, or nil otherwise. Used by the ifafaultinjection build
// to arm a below-the-seam fault decorator on retry.Inner (#5048).
func RetryingExecutorFrom(inner sourcecypher.Executor) *cypherretry.RetryingExecutor {
	target := inner
	if instrumented, ok := target.(*sourcecypher.InstrumentedExecutor); ok {
		target = instrumented.Inner
	}
	rne, ok := target.(reducerNeo4jExecutor)
	if !ok {
		return nil
	}
	return rne.retry
}
