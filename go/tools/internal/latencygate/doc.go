// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package latencygate holds the synthetic-corpus seeding half of the
// read-api-latency-gate command: seed-plan construction, Postgres and
// graph corpus writers, content/IaC/cloud-state fact builders, and the
// relational/graph count verification that proves the seeded corpus is
// the corpus the latency sweep measures. The command package keeps flag
// parsing, the sweep, budgets, and reporting; this package owns only
// corpus construction and verification so the command directory stays
// within the repository file-count cap.
package latencygate
