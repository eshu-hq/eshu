// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dependency owns repository-level code-dependency and provenance edge
// materialization: code-import repository edges, documentation edges,
// rationale edges, submodule pin edges, and the repo-dependency shared
// projection runner, acceptance gate, projection-epoch completion stamping and
// idle stale-epoch backfill, quarantine, replay, and telemetry.
//
// Handlers and runners in this package consume committed facts and shared
// projection intents through leaf contracts and never import the root reducer
// package or sibling domain subpackages.
package dependency
