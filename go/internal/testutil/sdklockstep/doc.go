// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sdklockstep verifies exhaustive wire-constant parity and registry
// length lockstep between core alias packages under go/internal and their
// pinned github.com/eshu-hq/eshu-sdk/runtimecontract packages.
//
// Callers supply a pin table mapping every exported wire constant name to its
// local alias symbol, SDK symbol, and historic wire literal. Verify inspects
// both the local package and the SDK package via go/packages and go/types so
// any added, removed, or drifted constant on either side fails loudly.
//
// This package is intended for tests only. No production file may import it.
package sdklockstep
