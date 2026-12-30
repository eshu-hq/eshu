// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package retry provides RetryingExecutor, an Executor decorator that retries
// transient Neo4j graph-write errors (deadlocks, lock acquisition timeouts,
// retryable connectivity loss, and the ANTLR parser interval race) with
// exponential backoff and jitter across single, grouped, and counted writes.
package retry
