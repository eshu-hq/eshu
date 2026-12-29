// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build invariants

package invariant

// invariantBuildTag is true when the binary is built with -tags=invariants,
// so violated assertions panic outside go test too (replay, staging, and
// invariant-audit builds). See notags.go for the default.
const invariantBuildTag = true
