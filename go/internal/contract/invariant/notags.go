// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !invariants

package invariant

// invariantBuildTag is false in default builds, so violated assertions take
// the production path (structured log plus reporter, never panic). Builds
// with -tags=invariants flip it via tags.go.
const invariantBuildTag = false
