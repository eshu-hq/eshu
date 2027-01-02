// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package rolechain is the Tier-3 reducer pilot: an out-of-process
// reducer-sdk/v1alpha1 plugin that computes IAM role-chain closure.
//
// Input facts are the canonical aws_iam_permission trust statements and
// aws_resource IAM role and user facts, the same inputs the bundled Tier-2
// iam_can_assume pack reads. The pack projects one hop: principal P may assume
// role R. This plugin builds the whole principal-to-role trust graph and walks
// it breadth-first, cycle-safe and bounded by MaxHops, to find every role a
// principal reaches through a chain of two or more assumptions. A bounded
// Tier-2 join cannot express that walk.
//
// Each reachable pair becomes one CloudResource-to-CloudResource EdgeType
// intent with mechanism "role_chain", the shortest hop count, and the
// intermediate role uids. Pairs whose shortest chain is one hop are left to
// the pack. Tombstoned facts drive exact-pair retracts: a pair the closure
// over every fact reaches but the closure over live facts does not is
// retracted.
//
// Reduce is pure: it never reads the clock, the network, or the filesystem,
// and its output depends only on the fact set, not on fact order. Handle and
// Serve wrap it in the SDK stream protocol for the binary in
// cmd/iam-role-chain. The module imports only the published eshu-sdk modules,
// yaml (tests only), and the standard library.
package rolechain
