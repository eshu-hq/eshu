// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package crossplanepath is the single, dependency-free path exclusion gate
// for Crossplane repository artifacts (#13461).
//
// IsExcludedPath reports whether a repository-relative file path identifies a
// test fixture, example manifest, or Kustomize patch file that must not emit
// CrossplaneXRD or CrossplaneComposition canonical/content entities, participate
// in Crossplane redrive sweeps, or produce Crossplane SATISFIED_BY / IMPLEMENTS
// edge correlation (satisfaction.triggerFact still triggers on excluded
// K8sResource facts so stale SATISFIED_BY edges retract cleanly).
//
// Rules:
//   - Backslashes are normalized to forward slashes, whitespace is trimmed,
//     and leading "./" or "/" prefixes are stripped.
//   - An empty path returns false (fail open on missing path metadata so
//     callers without a path do not silently drop valid artifacts).
//   - Any directory segment (excluding the final basename) whose lowercase
//     value equals "testdata", "test", "tests", "example", "examples", or
//     "__fixtures__" is excluded. Matching is exact per segment, never a
//     substring (for example, "attestations/xrd.yaml" and
//     "api-node-ab-test-proxy/xrd.yaml" are not excluded).
//   - Any basename whose lowercase value ends with "-patch.yaml" or
//     "-patch.yml" is excluded.
//
// This package is intentionally a leaf importing only the Go standard library
// so projector/canonical, content/shape, projector/crossplane/satisfaction,
// reducer/crossplane, and storage/postgres/crossplane share one exact rule
// without risk of import cycles.
package crossplanepath
