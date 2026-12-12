// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package bindings is a one-stop aggregator that imports every AWS service
// runtimebind package for its init side effect.
//
// The awsruntime, bindings, and coordinator/aws/freshness parity tests and the
// satellite eshu-collector-aws-cloud repository blank-import this package to
// ensure every production scanner is registered with awsruntime before
// DefaultScannerFactory resolves a claim. Core commands under go/cmd/... do
// not import this package. Adding a new scanner means adding one
// underscore-import line to bindings.go and no changes elsewhere.
package bindings
