// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package deploycontract holds the non-Go deploy contract tests evicted
// from go/internal/runtime (eshu-hq/eshu#13636): Docker Compose, Helm chart,
// deploy-checkout, linter-workflow, remote-E2E verifier, and scanner-worker
// binary contract tests that pin files outside the Go tree.
//
// The package has no production code. Every test reads repository files
// (compose YAML, Helm charts and values, deploy checkout pins, workflow
// YAML, Dockerfiles, and deployment docs) relative to the repository root
// and fails closed when a contract drifts: connection-budget overruns,
// unpinned images, missing preflight hooks, or binaries built from the
// wrong source. Tests that need a live deploy checkout read
// ESHU_DEPLOY_CHECKOUT and fail with the setup instruction when it is
// unset, so a plain `go test` never hangs waiting on the network.
//
// Relative paths resolve one directory deeper than their former home in
// go/internal/runtime: helpers take the root as an explicit argument.
package deploycontract
