// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package plugin is the starter Tier-3 reducer for Eshu. Copy this directory
// into a new repository, rename the module and the producer id, and replace
// Reduce with your own logic.
//
// A reducer plugin is a pure function from one claim's facts to candidate
// graph writes (intents). Core runs it out of process through the reducer
// extension host, over the reducer-sdk/v1alpha1 stdio protocol: one JSON
// request on stdin, NDJSON frames on stdout. The plugin never opens a
// database, a network connection, or a file; core admits every intent under
// the plugin's grants and does every write itself.
//
// The template emits one namespaced node (label NodeLabel, identity "id")
// per live aws_resource fact and a retract for each tombstoned one.
// Namespaced surfaces carry the producer prefix and need no grant; core
// stores nothing for them yet. To write a core label or edge type, declare it
// in manifest.yaml and ask the operator for a matching grant row
// (grant.example.json shows the shape).
//
// Reduce is deterministic: output depends only on the fact set, never on fact
// order, which the SDK conformance harness checks by permutation. A claim that
// would exceed its intent quota fails closed with zero intents rather than
// emitting a partial answer.
//
// Import boundary: only the standard library, eshu-sdk/reducer,
// eshu-sdk/runtimecontract, and yaml (tests) are allowed. boundary_test.go
// enforces it.
package plugin
