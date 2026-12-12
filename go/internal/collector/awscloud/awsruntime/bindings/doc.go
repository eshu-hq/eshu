// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package bindings is a one-stop aggregator that imports every AWS service
// runtimebind package for its init side effect.
//
// In this repository only the awsruntime, bindings, and
// coordinator/aws/freshness parity tests blank-import this package to verify
// every registered scanner against awsruntime before DefaultScannerFactory
// resolves a claim. Core commands under go/cmd/... do not import this package.
// Adding a new scanner means adding one underscore-import line to bindings.go
// and no changes elsewhere.
package bindings
