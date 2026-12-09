// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package mutate implements a small standalone Go AST mutation enumerator
// and single-site applier backing scripts/verify-go-mutation.sh (#12386).
//
// A Site is one syntactic mutation opportunity: a binary comparison,
// logical operator, boolean literal, arithmetic operator, or fmt.Errorf
// %w wrap verb whose source line intersects the diff-scoped changed lines.
// Sites lists them in source order; Apply rewrites exactly one site
// (addressed as line:col:OP) and formats the result with go/format, so
// output stays gofmt-stable and the surrounding file is untouched.
//
// Only go/parser and go/ast are used: no type information is needed, so
// the tool runs on any module without loading its dependencies.
package mutate
