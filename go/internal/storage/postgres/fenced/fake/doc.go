// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package fake provides a transactional db.ExecQueryer double for unit
// tests of stores built on package fenced. It answers the scope
// active-generation read, records every statement, and counts commits and
// rollbacks, so a store test can assert on bound SQL and arguments without a
// live Postgres. It holds no Eshu query knowledge beyond the fenced scope
// transaction shape.
package fake
