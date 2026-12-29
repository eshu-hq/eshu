// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package testrepo builds throwaway git repositories for the tests of the
// attestation packages (attestation/lanes and attestation/orders). It imports
// "testing" and is meant to be imported by test files only; production code
// must not depend on it.
//
// A Repo sits on a feature branch one commit ahead of main with
// refs/remotes/origin/main pointing at main, the shape every review-attest
// test needs. Git helpers strip the ambient repository pointers (GIT_DIR and
// friends) through attestation.GitEnv so a test run inside a git hook still
// talks only to its own scratch repository.
package testrepo
