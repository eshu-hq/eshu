// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package contract provides reusable fact-shape contract test helpers that
// any collector package can import to assert its emitted facts match the
// declared contract generated from specs/fact-kind-registry.v1.yaml.
//
// The helpers cover two concerns: fact-kind membership (emitted kinds must
// be a subset of declared kinds) and required payload keys (every declared
// required key must be present).
package contract
