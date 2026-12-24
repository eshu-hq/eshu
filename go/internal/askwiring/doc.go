// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package askwiring builds the Ask Eshu engine and returns a wired
// [ask.Handler] for the API surfaces that serve Ask (coreserve, used by the
// API satellites, and cmd/core-api / cmd/eshu-local-api in this repo).
//
// It is the single source of truth for engine construction, narration-posture
// derivation, and default-off semantics, so every surface wires the engine
// the same way while keeping each binary in its own package main.
package askwiring
