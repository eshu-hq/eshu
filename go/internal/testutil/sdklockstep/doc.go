// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sdklockstep verifies exhaustive wire-constant parity and registry
// length lockstep between core alias packages under go/internal and their
// pinned github.com/eshu-hq/eshu-sdk/runtimecontract packages.
//
// By default, callers supply a pin table mapping every exported wire constant
// in both the local package and the SDK package to its local alias symbol, SDK
// symbol, and historic wire literal. Verify inspects both packages via
// go/packages and go/types so any added, removed, or drifted constant on either
// side fails loudly.
//
// Two Spec options handle split or layered alias packages:
//   - Spec.LocalDirectAliasesOnly restricts local-package inspection to
//     exported constants declared directly as aliases of Spec.SDKPkg, excluding
//     non-SDK constants and indirect re-exports from other local packages
//     (which are pinned in their owning packages and covered transitively).
//   - Spec.PeerPartitionPkgs names sibling local packages whose direct SDKPkg
//     aliases partition ownership of Spec.SDKPkg with Spec.LocalPkg, verifying
//     that the combined partition covers SDKPkg with no gaps, overlaps, or
//     value drift.
//
// This package is intended for tests only. No production file may import it.
package sdklockstep
