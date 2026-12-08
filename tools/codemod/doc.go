// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package codemod implements a reusable Go AST rewrite runner for
// repository-wide refactors (package moves, import rewrites, API signature
// migrations) that are too structural for regex or manual find-and-replace.
//
// A Runner applies an ordered list of Transform implementations to parsed
// syntax trees (go/ast, go/parser) and writes the result back with
// go/format, so output stays gofmt-stable. The built-in transforms cover
// the two most common migration shapes: ImportPath (a moved package) and
// RenameCall (a renamed function or method selected by qualifier).
// RenameCall resolves its qualifier against the file's imports and skips
// selectors shadowed by a local declaration of the same name, so it never
// rewrites a same-named local method by mistake.
//
// Guarantees: transforms report whether they changed the tree, and the
// runner rewrites the file only on a real change, so a second run over
// rewritten output is a no-op (idempotent). Parse, format, and transform
// failures are returned as wrapped errors carrying the file path.
//
// Caller invariant: paths handed to RewriteFile must be regular Go source
// files; broken syntax fails the rewrite rather than being skipped.
package codemod

// This file carries the package documentation only; the runner lives in
// runner.go, the built-in transforms in transforms.go, and RenameCall's
// scope walk in scope.go.
