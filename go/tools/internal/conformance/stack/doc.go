// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package stack manages isolated Postgres and Neo4j instances, schema
// bootstrap, host binary compilation, managed background processes, Postgres
// queue polling, and canonical Neo4j graph snapshotting for conformance runs.
//
// In Docker mode (the default), each cell gets its own freshly created Postgres
// and Neo4j containers bound to dynamically allocated loopback ports on
// 127.0.0.1, eliminating port collisions across concurrent runs and removing
// any external compose-checkout dependency. Closing a Stack unconditionally
// removes its containers unless Keep is set.
//
// In no-Docker mode, Stack connects to caller-supplied Postgres and Neo4j
// endpoints using the same readiness, schema, queue, and graph-dump helpers.
package stack
